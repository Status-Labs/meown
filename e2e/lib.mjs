// Shared helpers for the browser tests. MEOWN_URL and CHROME override the defaults.
import { chromium } from 'playwright-core';
export const URL = process.env.MEOWN_URL ?? 'http://127.0.0.1:8080';
export const browser = await chromium.launch({ executablePath: process.env.CHROME ?? '/usr/bin/google-chrome', headless: true });
export const sfx = `${Date.now() % 100000}${Math.floor(Math.random() * 100)}`;
const errors = [];
// `expect` lists console errors this page is meant to produce (e.g. a 401 on a bad login).
export async function page(name, { expect = [], ...opts } = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1200, height: 760 }, ...opts });
  await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: URL });
  const p = await ctx.newPage();
  p.on('console', m => m.type() === 'error' && !expect.some(re => re.test(m.text())) && errors.push(`${name}: ${m.text()}`));
  p.on('pageerror', e => errors.push(`${name}: ${e}`));
  return p;
}
export async function signup(p, user, path = '/') {
  await p.goto(URL + path);
  if (path.startsWith('/invite/')) { // a refresh before signing up keeps the invite
    await p.waitForSelector('text=invited');
    await p.reload();
    await p.waitForSelector('text=invited');
  }
  if (!path.startsWith('/invite/')) await p.click('button.link'); // invite links open on sign-up
  await p.fill('input[placeholder=Username]', user);
  await p.fill('input[type=password]', 'password1');
  await p.click('button.primary');
  await p.waitForSelector('.dot.online');
}
export async function send(p, text) {
  await p.fill('.composer textarea', text);
  await p.keyboard.press('Enter');
}
export const step = (s) => console.log('  ✓', s);
// Fails the run if any page logged an error.
export async function finish() {
  await browser.close();
  if (errors.length) { console.log('console errors:', errors); process.exit(1); }
}
// Screenshots for eyeballing the UI: set SHOTS=<dir> to save them.
export async function shot(p, name) {
  if (!process.env.SHOTS) return;
  await p.waitForTimeout(250); // let fades finish
  await p.screenshot({ path: `${process.env.SHOTS}/${name}.png` });
}
