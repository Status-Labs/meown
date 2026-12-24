// Attachments: pick, drop, upload-then-send, size limit, inline images + viewer, and profile photo/name.
import { page, signup, send, step, finish, sfx, shot } from './lib.mjs';

const a = await page('alice'), b = await page('bob');
const an = 'alice' + sfx, bn = 'bob' + sfx;
await signup(a, an);
await signup(b, bn);
await b.keyboard.press('Control+k');
await b.fill('.switcher input', an);
await b.waitForSelector(`.switcher li:has-text("${an}")`);
await b.keyboard.press('Enter');
await send(b, 'send me the mockup?');
await a.click('.conv');
await a.waitForSelector('.msg .text:text("send me the mockup?")');

// A real PNG, drawn by the browser.
const png = Buffer.from(await a.evaluate(async () => {
  const c = Object.assign(document.createElement('canvas'), { width: 1600, height: 900 });
  const g = c.getContext('2d');
  g.fillStyle = '#e8743b'; g.fillRect(0, 0, 1600, 900);
  g.fillStyle = '#fff'; g.font = 'bold 200px sans-serif'; g.fillText('meown', 400, 520);
  const blob = await new Promise(r => c.toBlob(r, 'image/png'));
  return btoa(String.fromCharCode(...new Uint8Array(await blob.arrayBuffer())));
}), 'base64');

await a.setInputFiles('.composer input[type=file]', { name: 'mockup.png', mimeType: 'image/png', buffer: png });
await a.waitForSelector('.chip.done:has-text("mockup.png")');
await a.fill('.composer textarea', '');
await shot(a, 'tray');
step('picked image uploads with a preview chip');
await a.keyboard.press('Enter');
await a.waitForSelector('.msg .attachments .image img');
await b.waitForSelector('.msg .attachments .image img');
await b.waitForFunction(() => document.querySelector('.msg .attachments .image img')?.naturalWidth > 0);
const box = await b.$eval('.msg .attachments .image img', i => [i.clientWidth, i.clientHeight]);
if (box[0] !== 360 || box[1] !== 203) throw new Error('image not sized from its dimensions: ' + box);
step(`image-only message delivered live, preview ${box[0]}×${box[1]} reserved before load`);
await b.waitForSelector('.conv .preview:text("📷 Photo")');

await b.click('.msg .attachments .image');
await b.waitForSelector('.lightbox img');
await shot(b, 'lightbox');
await b.keyboard.press('Escape');
await b.waitForSelector('.lightbox', { state: 'detached' });
step('image opens full size and Esc closes it');

// Drop a file onto the conversation, then send it with text.
await a.evaluate(() => {
  const dt = new DataTransfer();
  dt.items.add(new File(['quarterly numbers\n'], 'notes.txt', { type: 'text/plain' }));
  const el = document.querySelector('.conversation');
  for (const type of ['dragenter', 'dragover', 'drop']) {
    el.dispatchEvent(new DragEvent(type, { dataTransfer: dt, bubbles: true, cancelable: true }));
  }
});
await a.waitForSelector('.chip.done:has-text("notes.txt")');
await send(a, 'notes attached');
await b.waitForSelector('.msg .file:has-text("notes.txt")');
const href = await b.getAttribute('.msg .file', 'href');
const text = await b.evaluate(async h => (await fetch(h)).text(), href);
if (text !== 'quarterly numbers\n') throw new Error('download returned: ' + text);
step('dropped file sent with text; download link works');

// Too-big files are rejected right away, and can be dismissed.
await a.setInputFiles('.composer input[type=file]', { name: 'huge.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(26 * 1024 * 1024) });
await a.waitForSelector('.chip.failed:has-text("25 MB")');
await shot(a, 'too-big');
await a.click('.chip.failed button[title=Remove]');
await a.waitForSelector('.tray', { state: 'detached' });
step('oversized file rejected instantly and dismissed');

// Pressing Enter mid-upload queues the send until the upload finishes.
await a.route('**/files?name=slow.bin', async r => { await new Promise(res => setTimeout(res, 600)); await r.continue(); });
await a.setInputFiles('.composer input[type=file]', { name: 'slow.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(2048, 7) });
await a.fill('.composer textarea', 'after upload');
await a.keyboard.press('Enter');
await a.waitForSelector('.composer button.primary:text("Uploading…")');
await b.waitForSelector('.msg:has-text("after upload") .file:has-text("slow.bin")');
step('Enter during upload sends once it finishes');

// Profile photo and name update live for others.
await a.click('.me-button');
await a.setInputFiles('.modal input[type=file]', { name: 'me.png', mimeType: 'image/png', buffer: png });
await a.waitForSelector('.sidebar header img.avatar');
await a.fill('.modal input:not([type=file])', 'Alice Wonder');
await a.click('.modal button.primary');
await a.waitForSelector('.modal button.primary:text("Saved")');
await shot(a, 'profile');
await a.click('.modal button[title=Close]');
await b.waitForSelector('.conv img.avatar');
await b.waitForSelector('.msg-meta .name:text("Alice Wonder")');
await b.waitForSelector('.conv .name:text("Alice Wonder")');
step('new photo and name appear live for the other person');
await shot(b, 'conversation');

await finish();
