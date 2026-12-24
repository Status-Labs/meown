// Sign-up, wrong password, DMs via Ctrl+K, optimistic send, unread badge, session persistence.
import { URL, page, signup, send, step, finish, sfx } from './lib.mjs';

const bad = await page('bad', { expect: [/status of 401/] });
await bad.goto(URL);
await bad.fill('input[placeholder=Username]', 'nobody' + sfx);
await bad.fill('input[type=password]', 'wrongpass');
await bad.click('button.primary');
await bad.waitForSelector('text=Wrong username or password.');
step('wrong password shows a clear error');

const a = await page('alice'), b = await page('bob');
const an = 'alice' + sfx, bn = 'bob' + sfx;
await signup(a, an);
await signup(b, bn);

await b.keyboard.press('Control+k');
await b.fill('.switcher input', an);
await b.waitForSelector(`.switcher li:has-text("${an}")`);
await b.keyboard.press('Enter');
await b.waitForSelector(`.conversation header .name:text("${an}")`);
const t = Date.now();
await send(b, 'hi alice');
await b.waitForSelector('.msg .text:text("hi alice")');
const echo = Date.now() - t;
await a.waitForSelector('.conv.unread');
step(`Ctrl+K opens a DM; local echo ${echo} ms; unread badge arrives`);

await a.click('.conv.unread');
await a.waitForSelector('.msg .text:text("hi alice")');
await send(a, 'hey bob');
await b.waitForSelector('.msg .text:text("hey bob")');
await b.waitForSelector('.msg.pending', { state: 'detached' });
step('reply delivered live');

await a.reload();
await a.waitForSelector('.dot.online');
await a.click('.conv');
await a.waitForSelector('.msg .text:text("hey bob")');
step('session and history survive a reload');

await finish();
