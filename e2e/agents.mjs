// AI agents: an owner creates one, a member gives it a task in a channel and sees its progress
// and answer. This test plays the agent runner; `make agent-e2e` runs real agents.
// The server needs MEOWN_RUNNER_TOKEN set to the token below (make check sets it).
import { URL, page, signup, send, step, finish, sfx, shot } from './lib.mjs';

const runnerToken = 'browser-tests-runner-token-0123456789';
const runner = async (path, body) => {
  const r = await fetch(`${URL}/api/v1/runner${path}`, {
    method: 'POST', headers: { Authorization: `Bearer ${runnerToken}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ runner: 'e2e' + sfx, ...body }),
  });
  if (!r.ok) throw new Error(`${path}: ${r.status} ${await r.text()}`);
  return r.status === 204 ? null : r.json();
};

const a = await page('alice');
await signup(a, 'alice' + sfx);
await a.click('text=+ New workspace');
await a.fill('.modal input', 'Agents ' + sfx);
await a.click('.modal button.primary');
await a.waitForSelector('.conversation header .name:text("# general")');

const agent = 'helper' + sfx;
await a.click('.section.ws button[title="AI agents"]');
await a.click('.modal button:text("New agent")');
await a.fill('input[name=name]', 'Helper');
await a.fill('input[name=username]', agent);
await a.selectOption('select[name=agent]', 'claude');
if (await a.inputValue('select[name=provider]') !== 'anthropic') throw new Error('Claude Code should switch the provider to Anthropic');
await a.selectOption('select[name=agent]', 'opencode');
await a.selectOption('select[name=provider]', 'openrouter');
await a.fill('input[name=model]', 'maker/model');
await a.fill('input[name=key]', 'sk-or-test-0123456789wxyz');
await a.check('.modal .check:has-text("general") input');
await shot(a, 'agent-form');
await a.click('.modal button:text("Create agent")');
await a.waitForSelector(`.modal .people:has-text("@${agent} · OpenCode · maker/model")`);
await shot(a, 'agent-list');
step('created an agent and added it to #general');

await a.click('.modal button:text("Edit")');
if (await a.inputValue('input[name=key]') !== '') throw new Error('the form shows the key');
await a.waitForSelector('input[name=key][placeholder*="wxyz"]');
await a.selectOption('select[name=limit]', '480');
await a.click('.modal button:text("Save")');
await a.waitForSelector('.modal button:text("New agent")');
await a.click('.modal button[title=Close]');
step('changed it, keeping its key');

const box = '.composer textarea';
await a.type(box, 'mail me@hel');
if (await a.locator('.people-list').count()) throw new Error('an email address opened the people picker');
await a.fill(box, '');
await a.type(box, '👋 hey @hel');
await a.waitForSelector(`.people-list button.on:has-text("@${agent}")`);
await shot(a, 'mention-picker');
await a.keyboard.press('Escape');
await a.waitForSelector('.people-list', { state: 'detached' });
await a.type(box, 'p');
await a.waitForSelector('.people-list');
await a.keyboard.press('Enter');
await a.keyboard.type('count the files');
if (await a.inputValue(box) !== `👋 hey @${agent} count the files`) throw new Error('wrong draft: ' + await a.inputValue(box));
step('typing @hel suggests the agent; Escape closes, Enter completes');

await a.keyboard.press('Enter');
await a.waitForSelector('.msg:has-text("Waiting to start")');
const task = await runner('/claim');
if (task.api_key !== 'sk-or-test-0123456789wxyz' || task.time_limit_minutes !== 480) throw new Error('wrong task: ' + JSON.stringify(task));
await runner(`/tasks/${task.id}/sync`, { after: task.inputs[0].id, progress: '2 steps: ls' });
await a.waitForSelector('.msg:has-text("Working… 2 steps: ls")');
await runner(`/tasks/${task.id}/answer`, { turn: 1, text: 'There are 12 files.' });
await runner(`/tasks/${task.id}/finish`, { after: task.inputs[0].id, state: 'done', summary: '5s, 2 steps' });
await a.waitForSelector('.msg:has-text("Finished (5s, 2 steps)")');
await a.waitForSelector('.msg:has-text("There are 12 files.")');
await shot(a, 'agent-task');
step('a mention started a task; progress and the answer appeared');

await a.click('.section.ws button[title="AI agents"]');
await a.click('.modal button:text("Edit")');
await a.click('.modal button:text("Remove agent")');
await a.click('.modal button:text("Really remove?")');
await a.waitForSelector('.modal button:text("New agent")');
if (await a.locator('.modal .people li').count()) throw new Error('agent still listed');
await a.click('.modal summary:text("Removed agents")');
await a.waitForSelector('.modal .removed:has-text("Tasks: 1. Removed")');
await shot(a, 'agent-removed-list');
step('removed it; the owner still sees its record');

await a.keyboard.press('Escape');
const old = a.locator('.msg.head', { hasText: '(removed)' }).first();
await old.waitFor();
if (!await old.locator('.avatar').count() || !(await old.locator('.name').first().innerText())) throw new Error('a removed agent lost its name or avatar');
await a.reload();
await a.click('.conv.channel:has-text("general")');
await old.waitFor();
await shot(a, 'agent-removed');
step('its messages keep their name and avatar, also after a reload');
await finish();
