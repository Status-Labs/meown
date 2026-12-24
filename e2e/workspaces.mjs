// End-to-end: workspace, channel, guest invite link, live chat, Ctrl+K, revoking a guest.
// Run with the server up: make e2e  (MEOWN_URL and CHROME override the defaults)
import { URL, page, signup, step, finish, sfx } from './lib.mjs';

const owner = await page('owner');
await signup(owner, 'own' + sfx);
await owner.click('text=+ New workspace');
await owner.fill('.modal input', 'Acme ' + sfx);
await owner.click('.modal button.primary');
await owner.waitForSelector('.conversation header .name:text("# general")');
step('workspace created, #general opened');

await owner.click('.section.ws button[title="New channel"]');
await owner.fill('.modal input', 'Launch Plan');
await owner.click('.modal button.primary');
await owner.waitForSelector('.conversation header .name:text("# launch-plan")');
step('channel created with slugged name #launch-plan');
await owner.fill('.composer textarea', 'kickoff tomorrow');
await owner.keyboard.press('Enter');

// Guest invite to #launch-plan only
await owner.click('.section.ws button[title="Invite people"]');
await owner.click('.segmented button:text("Guest")');
await owner.check('.modal .check:has-text("launch-plan") input');
await owner.click('.modal button:text("Create invite link")');
const link = await owner.inputValue('.copy-row input');
await owner.click('.copy-row button');
await owner.waitForSelector('.copy-row button:text("Copied")');
await owner.click('.modal button[title=Close]');
step('guest invite link: ' + link.replace(URL, ''));

// Partner opens the link, signs up, accepts
const partner = await page('partner');
await signup(partner, 'partner' + sfx, new globalThis.URL(link).pathname);
await partner.waitForSelector('.modal .invite-card');
console.log('   invite card:', (await partner.textContent('.invite-card')).replace(/\s+/g, ' '));
await partner.click('.modal button:text("Join workspace")');
await partner.waitForSelector('.conversation header .name:text("# launch-plan")');
await partner.waitForSelector('.msg .text:text("kickoff tomorrow")');
const chans = await partner.$$eval('.conv.channel .name', els => els.map(e => e.textContent));
if (chans.length !== 1) throw new Error('guest sees channels: ' + chans);
step('guest joined via link, sees only ' + chans);
await owner.waitForSelector('.conv.channel:has-text("launch-plan") .pill:text("shared")');
await owner.click('.conv.channel:has-text("launch-plan")');
await owner.waitForSelector('.conversation header .shared');
step('owner sees #launch-plan flagged as shared with guests');

// Live chat both ways
await partner.fill('.composer textarea', 'hello from the partner');
await partner.keyboard.press('Enter');
await owner.waitForSelector('.msg .text:text("hello from the partner")');
step('guest message delivered live to owner');

// Ctrl+K finds channels
await owner.keyboard.press('Control+k');
await owner.fill('.switcher input', 'gen');
await owner.waitForSelector('.switcher li:has-text("general")');
await owner.keyboard.press('Enter');
await owner.waitForSelector('.conversation header .name:text("# general")');
step('Ctrl+K jumps to #general');

// Revoke the guest: channel disappears live
await owner.click('.section.ws button[title="People"]');
await owner.click('.people li:has-text("partner") button:text("Revoke access")');
await owner.waitForFunction(() => !document.querySelector('.people')?.textContent.includes('partner'));
await partner.waitForSelector('.conv.channel', { state: 'detached' });
await partner.waitForSelector('.empty');
step('revoked guest lost the channel and workspace instantly');
await owner.click('.modal button[title=Close]');

await finish();
