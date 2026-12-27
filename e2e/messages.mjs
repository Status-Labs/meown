// Presence, typing, reactions, replies, edit (↑), delete, read state across devices, and search.
import { URL, page, signup, send, step, finish, sfx, shot } from './lib.mjs';

const a = await page('alice'), b = await page('bob'), c = await page('carol');
const an = 'alice' + sfx, bn = 'bob' + sfx, cn = 'carol' + sfx;
await signup(a, an);
// Like Safari on iPhones, which has no notifications.
await b.addInitScript(() => { delete window.Notification; });
await signup(b, bn);
await signup(c, cn);
async function dm(p, who, text) {
  await p.keyboard.press('Control+k');
  await p.fill('.switcher input', who);
  await p.waitForSelector(`.switcher li:has-text("@${who}")`);
  await p.keyboard.press('Enter');
  await p.waitForSelector(`.conversation header .name:text("${who}")`);
  await send(p, text);
}
await dm(b, an, 'hello alice');
await dm(c, an, 'hi from carol');
await a.click(`.conv:has-text("${bn}")`);
await a.waitForSelector('.msg .text:text("hello alice")');

await a.waitForSelector(`.conv:has-text("${bn}") .presence.on`);
await a.waitForSelector('.conversation header .active-now');
step('presence: online dot and "Active now"');

await a.type('.composer textarea', 'the launch plan is rea');
await b.waitForSelector(`.typing-line:has-text("${an} is typing…")`);
await a.fill('.composer textarea', 'the launch plan is ready');
await a.keyboard.press('Enter');
await b.waitForSelector('.msg .text:text("the launch plan is ready")');
await b.waitForFunction(() => document.querySelector('.typing-line').textContent === '');
step('typing indicator shows while typing and clears on send');

const row = '.msg:has(.text:text("the launch plan is ready"))';
await b.hover(row);
await b.click(`${row} button[title=React]`);
await b.click(`${row} .picker button[title="🎉"]`);
await a.waitForSelector(`${row} .reaction:has-text("🎉") span:text("1")`);
await a.click(`${row} .reaction:has-text("🎉")`);
await b.waitForSelector(`${row} .reaction:has-text("🎉") span:text("2")`);
await a.waitForSelector(`${row} .reaction.mine`);
step('reactions add and count live for both');

await b.hover(row);
await b.click(`${row} button[title=Reply]`);
await b.waitForSelector('.replying:has-text("the launch plan is ready")');
await send(b, 'great, shipping it');
await a.waitForSelector('.msg:has(.text:text("great, shipping it")) .quote:has-text("the launch plan is ready")');
step('reply quotes the original');
await shot(a, 'messages');

await a.click('.composer textarea');
await a.keyboard.press('ArrowUp');
await a.waitForSelector('.editor textarea');
await a.fill('.editor textarea', 'the launch plan v2 is ready');
await a.keyboard.press('Enter');
await b.waitForSelector('.msg .text:has-text("the launch plan v2 is ready") .edited');
await b.waitForSelector('.quote:has-text("the launch plan v2 is ready")');
step('↑ edits your last message; others see "(edited)" and the updated quote');

await send(a, 'oops wrong chat');
const oops = '.msg:has(.text:text("oops wrong chat"))';
await b.waitForSelector(oops);
await a.hover(oops);
await a.click(`${oops} button[title=Delete]`);
await a.click(`${oops} .danger-link`);
await b.waitForSelector(oops, { state: 'detached' });
step('delete removes the message for everyone');

// Read state syncs across devices: alice reads on one, the other's badge clears.
const a2 = await page('alice-laptop');
await a2.goto(URL);
await a2.fill('input[placeholder=Username]', an);
await a2.fill('input[type=password]', 'password1');
await a2.click('button.primary');
await a2.waitForSelector('.dot.online');
await a.click(`.conv:has-text("${cn}")`);
await send(b, 'are you there?');
await a2.waitForSelector(`.conv.unread:has-text("${bn}")`);
await a.waitForSelector(`.conv.unread:has-text("${bn}")`);
await a.click(`.conv:has-text("${bn}")`);
await a2.waitForSelector(`.conv.unread:has-text("${bn}")`, { state: 'detached' });
step('reading on one device clears the badge on the other');
await a2.reload();
await a2.waitForSelector('.dot.online');
if (await a2.$(`.conv.unread:has-text("${bn}")`)) throw new Error('unread came back after reload');
step('read state survives a reload (server-side)');

await a.keyboard.press('Control+Shift+F');
await a.fill('.modal input', 'lau pla');
await a.waitForSelector('.results li:has-text("the launch plan v2 is ready")');
await shot(a, 'search');
await a.click('.results li:has-text("the launch plan v2 is ready")');
await a.waitForSelector('.msg.flash .text:has-text("the launch plan v2 is ready")');
step('search finds by word prefixes and jumps to the message');

await finish();
