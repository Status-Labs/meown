// Speed: instant start from the local cache (even offline), and a long history stays fast.
import { URL, page, signup, step, finish, sfx } from './lib.mjs';

const api = async (path, token, body, method = 'POST') => {
  const r = await fetch(URL + '/api/v1' + path, {
    method, headers: { 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
    body: body && JSON.stringify(body),
  });
  return r.json();
};

const an = 'alice' + sfx, bn = 'bob' + sfx;
const a = await page('alice', { expect: [/ERR_FAILED|ERR_INTERNET_DISCONNECTED|WebSocket/] });
await signup(a, an);
const bob = await api('/auth/signup', null, { username: bn, password: 'password1' });
const dm = await api('/dms', bob.token, { username: an });

// 1200 messages of history.
for (let i = 0; i < 1200; i += 100) {
  await Promise.all(Array.from({ length: 100 }, (_, j) =>
    api(`/conversations/${dm.id}/messages`, bob.token, { body: `history ${i + j}`, client_id: `h${i + j}` })));
}
await a.reload();
await a.click(`.conv:has-text("${bn}")`);
await a.waitForSelector('.msg .text:text("history 1199")');
step('1200-message conversation opens at the latest page');

// Cached snapshot: reload with the API unreachable and the chat still appears at once.
await a.waitForFunction(() => localStorage.getItem('meown.cache')?.includes('history 1199'));
await a.route('**/api/**', r => r.abort());
const t0 = Date.now();
await a.reload();
await a.waitForSelector('.msg .text:text("history 1199")');
step(`offline reload shows the last chat from cache in ${Date.now() - t0} ms`);
await a.unroute('**/api/**');
await a.waitForSelector('.dot.online', { timeout: 15000 });
step('reconnects once the server is reachable again');

// Scroll all the way up, loading every page.
const loaded = async () => a.$$eval('.msg', els => els.length);
for (let i = 0; i < 40 && (await loaded()) < 1200; i++) {
  await a.$eval('.messages', el => el.scrollTop = 0);
  await a.waitForTimeout(120);
}
const n = await loaded();
if (n < 1200) throw new Error('only loaded ' + n);
step(`scrolled back through all ${n} messages`);
const skipped = await a.$$eval('.msg', els => els.filter(el => getComputedStyle(el).contentVisibility === 'auto').length);
if (skipped < 1100) throw new Error('rows not using content-visibility:auto: ' + skipped);

// With 1200 rows mounted, a live message still lands fast.
await a.$eval('.messages', el => el.scrollTop = el.scrollHeight);
const times = [];
for (let i = 0; i < 5; i++) {
  const text = `live ${i} ${Date.now()}`;
  const t = Date.now();
  await api(`/conversations/${dm.id}/messages`, bob.token, { body: text });
  await a.waitForSelector(`.msg .text:text("${text}")`);
  times.push(Date.now() - t);
}
times.sort((x, y) => x - y);
if (times[2] > 150) throw new Error('slow delivery with long history: ' + times);
step(`live message with 1200 rows on screen: median ${times[2]} ms (server round trip included)`);

await finish();
