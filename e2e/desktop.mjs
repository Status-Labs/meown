// The desktop glue (desktop/src/desktop.js) in the real UI, with the Tauri bridge stubbed:
// the app runs in desktop mode (absolute server URL), and every shell call is recorded.
import { readFileSync } from 'node:fs';
import { URL, page, signup, send, step, finish, sfx, shot } from './lib.mjs';

const glue = readFileSync(new globalThis.URL('../desktop/src/desktop.js', import.meta.url), 'utf8');
const d = await page('desktop');
await d.addInitScript(({ server }) => {
  localStorage.setItem('meown.server', server);
  window.__calls = [];
  window.__invite = null;
  window.__shown = [];
  window.Notification = class { // the shell's, which only shows them
    static permission = 'granted';
    constructor(title, options) { window.__shown.push(options); }
  };
  window.__TAURI_INTERNALS__ = {
    invoke: async (cmd, args) => {
      window.__calls.push([cmd, args]);
      if (cmd === 'take_invite') { const c = window.__invite; window.__invite = null; return c; }
      if (cmd === 'check_update') return '0.1.99';
      if (cmd === 'install_update') throw 'no network';
      return null;
    },
  };
}, { server: URL });
await d.addInitScript(glue);
const calls = (cmd) => d.evaluate(c => window.__calls.filter(x => x[0] === c).map(x => x[1]), cmd);

await signup(d, 'desk' + sfx);
await d.waitForSelector('.login', { state: 'detached' });
if (!(await calls('take_invite')).length) throw new Error('take_invite not called on startup');
step('desktop mode signs in against the server URL; startup asks for a pending invite');

// Unread count -> tray badge, from the "(n) Meown" title.
const b = await page('bob');
await signup(b, 'bob' + sfx);
await b.keyboard.press('Control+k');
await b.fill('.switcher input', 'desk' + sfx);
await b.waitForSelector(`.switcher li:has-text("@desk${sfx}")`);
await b.keyboard.press('Enter');
await send(b, 'ping one');
await send(b, 'ping two');
await d.waitForFunction(() => window.__calls.some(c => c[0] === 'set_unread' && c[1].count === 2));
await d.click(`.conv:has-text("bob${sfx}")`);
await d.waitForFunction(() => window.__calls.filter(c => c[0] === 'set_unread').at(-1)[1].count === 0);
step('unread count goes to set_unread (2, then 0 after reading)');

// Clicking a notification opens its conversation. The shell reports the id it was given.
const own = await page('owner');
await signup(own, 'own' + sfx);
await d.keyboard.press('Control+k');
await d.fill('.switcher input', 'own' + sfx);
await d.waitForSelector(`.switcher li:has-text("@own${sfx}")`);
await d.keyboard.press('Enter');
await d.waitForSelector(`.conversation header:has-text("own${sfx}")`);
const before = await d.evaluate(() => window.__shown.length);
await send(b, 'over here');
await d.waitForFunction(n => window.__shown.length > n, before);
await d.evaluate(() => window.__meownNotificationClick(window.__shown.at(-1).id));
await d.waitForSelector(`.conversation header:has-text("bob${sfx}")`);
step('clicking a notification opens its conversation');

// Links that would open a tab go to the system browser instead.
await d.setInputFiles('input[type=file]', { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('hello') });
await d.waitForSelector('.tray .chip.done');
await d.click('.composer textarea');
await d.keyboard.press('Enter');
const link = '.msg a.file:has-text("notes.txt")';
await d.waitForSelector(link);
const pagesBefore = d.context().pages().length;
await d.click(link);
const opened = await calls('plugin:opener|open_url');
if (opened.length !== 1 || !opened[0].url.startsWith(URL + '/api/v1/files/')) throw new Error('open_url: ' + JSON.stringify(opened));
if (d.context().pages().length !== pagesBefore) throw new Error('a tab opened inside the app');
step('file links open in the system browser with the absolute signed URL');

// A meown://invite link: the shell holds the code and pokes the page.
await own.click('text=+ New workspace');
await own.fill('.modal input', 'Desk ' + sfx);
await own.click('.modal button.primary');
await own.waitForSelector('.conversation header .name:text("# general")');
const token = await own.evaluate(() => JSON.parse(localStorage.getItem('meown.session')).token);
const hdr = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
const { workspaces } = await (await fetch(`${URL}/api/v1/workspaces`, { headers: hdr })).json();
const ws = workspaces.find(w => w.name === 'Desk ' + sfx);
const inv = await (await fetch(`${URL}/api/v1/workspaces/${ws.id}/invites`, { method: 'POST', headers: hdr, body: '{"role":"member"}' })).json();
await d.evaluate(code => { window.__invite = code; }, inv.code);
await Promise.all([d.waitForNavigation(), d.evaluate(() => window.__meownInvite())]);
await d.waitForSelector(`.modal:has-text("Desk ${sfx}")`);
await d.click('.modal button:text("Join workspace")');
await d.waitForSelector(`.sidebar :text("Desk ${sfx}")`);
if (new globalThis.URL(d.url()).pathname !== '/') throw new Error('URL not cleaned up: ' + d.url());
step('meown://invite: the app reloads at /invite/<code> and offers to join');

await d.waitForSelector('.desktop-update:has-text("Meown 0.1.99 is ready")');
await shot(d, 'desktop-update');
await d.click('.desktop-update button:text("Update")');
await d.waitForSelector('.desktop-update:has-text("didn’t install") a[target=_blank]');
if ((await calls('install_update')).length !== 1) throw new Error('install_update not called once');
step('an update is offered; if it fails, there is a download link');

await d.keyboard.press('Control+q');
if (!(await calls('quit')).length) throw new Error('Ctrl+Q did not quit');
step('Ctrl+Q asks the shell to quit');
await finish();
