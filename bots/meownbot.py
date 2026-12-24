"""Tiny helper for writing Meown bots in plain Python (standard library only).

A bot is a web server that Meown calls:
  - a slash command (/roll) arrives as {"type": "command", ...}; whatever text you return is
    posted in the conversation as the bot.
  - a message in a channel the bot belongs to arrives as {"type": "message.created", ...}.
    Messages written by bots are never delivered, so bots can't loop.
To post at any other time, call the REST API with the bot's token (bot.send, bot.react, bot.api).

    bot = Bot("echobot", "Echo")

    @bot.command("echo", "Say it back")
    def echo(ctx):
        return ctx.text

    bot.run()

scripts/bot.sh registers the bot and starts it with these environment variables:
  MEOWN_SERVER          http://127.0.0.1:8080
  MEOWN_BOT_TOKEN       the bot's API token (mwk_...)
  MEOWN_WEBHOOK_SECRET  checks that requests really come from Meown
  MEOWN_BOT_PORT        where to listen
"""
import hashlib
import hmac
import json
import os
import sys
import threading
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Context:
    """One incoming command or message."""

    def __init__(self, bot, event):
        self.bot = bot
        self.event = event
        self.conversation_id = event.get("conversation_id") or event.get("message", {}).get("conversation_id")
        self.message = event.get("message")  # set for message events
        self.user = event.get("user")  # set for commands: who typed it
        self.text = (event.get("text") if self.message is None else self.message.get("body")) or ""

    def reply(self, text, **kw):
        """Post in the same conversation; for messages, as a reply to that message."""
        if self.message is not None:
            kw.setdefault("reply_to", self.message["id"])
        return self.bot.send(self.conversation_id, text, **kw)


class Bot:
    def __init__(self, username, display_name=""):
        self.username = username
        self.display_name = display_name or username
        self.commands = {}  # name -> (description, handler)
        self.message_handlers = []
        self.server = os.environ.get("MEOWN_SERVER", "http://127.0.0.1:8080").rstrip("/")
        self.token = os.environ.get("MEOWN_BOT_TOKEN", "")
        self.secret = os.environ.get("MEOWN_WEBHOOK_SECRET", "")

    # --- registering handlers ---

    def command(self, name, description=""):
        def wrap(fn):
            self.commands[name] = (description, fn)
            return fn
        return wrap

    def on_message(self, fn):
        self.message_handlers.append(fn)
        return fn

    # --- REST API, as the bot ---

    def api(self, method, path, body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.server + "/api/v1" + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + self.token)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=10) as r:
                raw = r.read()
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"{method} {path}: {e.code} {e.read().decode(errors='replace')}") from None
        return json.loads(raw) if raw else None

    def send(self, conversation_id, text, reply_to=None):
        body = {"body": text}
        if reply_to:
            body["reply_to_id"] = reply_to
        return self.api("POST", f"/conversations/{conversation_id}/messages", body)

    def react(self, message_id, emoji):
        return self.api("PUT", f"/messages/{message_id}/reactions/{urllib.parse.quote(emoji)}")

    def later(self, seconds, fn, *args):
        """Run fn after a delay, in the background (e.g. to post a reminder)."""
        t = threading.Timer(seconds, self._safe, (fn, *args))
        t.daemon = True
        t.start()

    # --- serving ---

    def manifest(self):
        return {"username": self.username, "display_name": self.display_name,
                "commands": [{"command": n, "description": d} for n, (d, _) in self.commands.items()]}

    def verify(self, headers, body):
        if not self.secret:
            return True
        ts = headers.get("X-Meown-Timestamp", "")
        if not ts.isdigit() or abs(time.time() - int(ts)) > 300:
            return False
        want = "v1=" + hmac.new(self.secret.encode(), ts.encode() + b"." + body, hashlib.sha256).hexdigest()
        return hmac.compare_digest(want, headers.get("X-Meown-Signature", ""))

    def handle(self, event):
        ctx = Context(self, event)
        if event.get("type") == "command":
            entry = self.commands.get(event.get("command"))
            if entry is None:
                return {"text": f"I don't know /{event.get('command')}"}
            log(f"/{event['command']} {ctx.text!r} from @{ctx.user['username']}")
            out = entry[1](ctx)
            return {"text": out} if isinstance(out, str) else (out or {})
        if event.get("type") == "message.created":
            log(f"message in {ctx.conversation_id}: {ctx.text!r}")
            # Answer Meown right away; handlers that call the API run in the background.
            for fn in self.message_handlers:
                threading.Thread(target=self._safe, args=(fn, ctx), daemon=True).start()
        return {}

    def _safe(self, fn, *args):
        try:
            fn(*args)
        except Exception:
            traceback.print_exc()

    def run(self):
        if "--manifest" in sys.argv:
            print(json.dumps(self.manifest()))
            return
        bot = self
        port = int(os.environ.get("MEOWN_BOT_PORT", "9000"))

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                if not bot.verify(self.headers, body):
                    log("rejected a request with a bad signature")
                    self.send_response(401)
                    self.end_headers()
                    return
                try:
                    out = json.dumps(bot.handle(json.loads(body))).encode()
                except Exception:
                    traceback.print_exc()
                    self.send_response(500)
                    self.end_headers()
                    return
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(out)))
                self.end_headers()
                self.wfile.write(out)

            def log_message(self, *a):
                pass

        srv = ThreadingHTTPServer(("127.0.0.1", port), Handler)
        log(f"@{self.username} listening on http://127.0.0.1:{port} (Ctrl+C to stop)")
        try:
            srv.serve_forever()
        except KeyboardInterrupt:
            pass


def log(msg):
    print(time.strftime("%H:%M:%S"), msg, flush=True)
