# Demo bots

Small example bots for trying Meown's bot features locally. Each one is a single Python file
using only the standard library and `meownbot.py`.

| Bot | Username | What it shows |
| --- | --- | --- |
| `echo.py` | `@echobot` | Slash commands: `/echo hi`, `/roll 2d6`. The returned text is posted as the bot. |
| `cat.py` | `@catbot` | Message events: reacts 🐱 to messages about cats, replies "pong" to "ping". |
| `remind.py` | `@remindbot` | Posting later through the API: `/remind 30s check the oven`. |

## Running one
You need a local server (`make server`), the CLI signed in as a workspace owner
(`bin/meown login`), and `jq`.
```sh
make bot BOT=echo WS=werk CH=general            # or: scripts/bot.sh echo werk general random
```
The script:
1. creates the bot in the workspace, or updates it if it already exists;
2. issues new credentials, which revokes the old token;
3. adds the bot to the channels you name;
4. runs the bot on a free local port (`PORT=9000` picks one).

Ctrl+C stops the bot. Run several bots in separate terminals.

## Writing a new one
Add `bots/<name>.py`, and `make bot BOT=<name>` will pick it up:
```python
from meownbot import Bot

bot = Bot("weatherbot", "Weather")          # username (2-32 chars: a-z 0-9 _), display name

@bot.command("weather", "Today's weather, e.g. /weather Denver")
def weather(ctx):                           # ctx.text, ctx.user, ctx.conversation_id
    return f"Sunny in {ctx.text or 'Meownville'}"   # posted as the bot

@bot.on_message                             # every message in the bot's channels, except bots'
def watch(ctx):                             # runs in the background; use the API to act
    if "rain" in ctx.text:
        ctx.reply("☔ bring an umbrella")    # also: bot.send, bot.react, bot.later, bot.api

bot.run()
```
The slash commands come from the `@bot.command` decorators. They are registered each time the
bot starts. Requests are checked against `MEOWN_WEBHOOK_SECRET`, and ones with a bad signature
are rejected. Usernames are unique across the server, so a bot can't reuse a person's username.
