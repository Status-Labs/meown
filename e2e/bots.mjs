// Bots: a webhook bot answers a slash command and replies to messages through the API.
// The server must allow local webhooks (MEOWN_WEBHOOK_ALLOW_PRIVATE=1; make check sets it).
import http from 'node:http';
import { URL, page, signup, send, step, finish, sfx, shot } from './lib.mjs';

const api = async (token, method, path, body) => {
  const r = await fetch(`${URL}/api/v1${path}`, {
    method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
  });
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${await r.text()}`);
  return r.status === 204 ? null : r.json();
};

// The bot: /echo answers inline, /fail errors, and any message gets a reply via the API.
let botToken;
const gif = Buffer.from('R0lGODlhQAAwAIAAAP8AAAAAACwAAAAAQAAwAAACOoSPqcvtD6OctNqLs968+w+G4kiW5omm6sq27gvH8kzX9o3n+s73/g8MCofEovGITCqXzKbzCY1Kp9QCADs=', 'base64');
const hook = http.createServer(async (req, res) => {
  if (req.url === '/cat') { // a page about a GIF, for the link preview
    res.writeHead(200, { 'Content-Type': 'text/html' }).end('<meta property="og:title" content="Cat"><meta property="og:image" content="/cat.gif">');
    return;
  }
  if (req.url === '/cat.gif') { res.writeHead(200, { 'Content-Type': 'image/gif' }).end(gif); return; }
  let body = '';
  for await (const c of req) body += c;
  const e = JSON.parse(body);
  if (e.type === 'command') {
    if (e.command === 'fail') { res.writeHead(500).end(); return; }
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ text: `echo: ${e.text}` }));
    return;
  }
  res.writeHead(204).end();
  if (e.type === 'message.created') {
    await api(botToken, 'POST', `/conversations/${e.message.conversation_id}/messages`, { body: `I saw: ${e.message.body}` });
  }
});
await new Promise(r => hook.listen(0, '127.0.0.1', r));

const a = await page('alice', { expect: [/502/] });
await signup(a, 'alice' + sfx);
await a.click('text=+ New workspace');
await a.fill('.modal input', 'Bots ' + sfx);
await a.click('.modal button.primary');
await a.waitForSelector('.conversation header .name:text("# general")');
const token = await a.evaluate(() => JSON.parse(localStorage.getItem('meown.session')).token);
const { workspaces } = await api(token, 'GET', '/workspaces');
const ws = workspaces.find(w => w.name === 'Bots ' + sfx);
const bot = await api(token, 'POST', `/workspaces/${ws.id}/bots`, {
  username: 'helper' + sfx, display_name: 'Helper', webhook_url: `http://127.0.0.1:${hook.address().port}/`,
  commands: [{ command: 'echo', description: 'Say it back' }, { command: 'fail', description: 'Always fails' }],
});
botToken = bot.token;
const { conversations } = await api(token, 'GET', '/conversations');
const general = conversations.find(c => c.workspace_id === ws.id && c.name === 'general');
await api(token, 'POST', `/conversations/${general.id}/members`, { username: 'helper' + sfx });
step('bot created and added to #general via the API');

await a.type('.composer textarea', '/ec');
await a.waitForSelector('.cmd-list button:has-text("/echo")');
await shot(a, 'bot-commands');
await a.keyboard.press('Tab');
await a.waitForFunction(() => document.querySelector('.composer textarea').value === '/echo ');
await a.type('.composer textarea', 'hello there');
await a.keyboard.press('Enter');
const reply = '.msg:has(.text:text("echo: hello there"))';
await a.waitForSelector(reply);
await a.waitForSelector(`${reply} .bot-tag`);
step('slash command: picker, Tab completes, bot reply shows with a BOT tag');

await send(a, 'hi bot');
await a.waitForSelector('.msg .text:text("I saw: hi bot")');
step('webhook: the bot hears a message and answers through the API');

await send(a, '/fail now');
await a.waitForSelector('.cmd-error:has-text("/fail")');
await shot(a, 'bot-reply');
step('a failing command shows an error by the composer');

await send(a, '/notacommand stays text');
await a.waitForSelector('.msg .text:text("/notacommand stays text")');
step('unknown /words are sent as ordinary messages');

const cat = `http://127.0.0.1:${hook.address().port}/cat`;
await a.fill('.composer textarea', `look (${cat}).`);
await a.keyboard.press('Enter');
const row = `.msg:has(.text a[href="${cat}"]):not(:has-text("I saw"))`; // the bot repeats it
await a.waitForFunction(sel => document.querySelector(sel)?.naturalWidth === 64, `.preview a[href="${cat}"] img`);
await shot(a, 'link-preview');
await a.hover(row);
await a.click(`${row} .preview button[title="Remove preview"]`);
await a.waitForSelector(`${row} .preview`, { state: 'detached' });
step('a link is clickable and shows its GIF; the author can remove the preview');

hook.close();
await finish();
