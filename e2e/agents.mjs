// AI agents: an owner creates one, a member gives it a task in a channel and sees its progress
// and answer. This test plays the agent runner; `make agent-e2e` runs real agents.
// The server needs MEOWN_RUNNER_TOKEN set to the token below (make check sets it).
import http from 'node:http';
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

const a = await page('alice', { expect: [/400/] });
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
step('changed it, keeping its key');

const app = http.createServer((req, res) => {
  const ok = req.headers.authorization === 'Bearer app-token-0123456789';
  res.writeHead(ok ? 200 : 401, { 'Content-Type': 'application/json' }).end('{}');
});
await new Promise(r => app.listen(0, '127.0.0.1', r));
await a.click('.modal button:text("Edit")');
await a.click('.modal button:text("Connect an app")');
await a.fill('input[name=conn_name]', 'tasks');
await a.fill('input[name=conn_url]', `http://127.0.0.1:${app.address().port}/mcp`);
await a.fill('input[name=conn_token]', 'wrong');
await a.click('.modal button:text("Save")');
await a.waitForSelector('.modal .error:has-text("tasks didn\'t accept the token")');
await a.fill('input[name=conn_token]', 'app-token-0123456789');
await shot(a, 'agent-connection');
await a.click('.modal button:text("Save")');
await a.waitForSelector('.modal button:text("New agent")');
app.close(); // saving again doesn't need the app
await a.click('.modal button:text("Edit")');
await a.waitForSelector('input[name=conn_token][placeholder*="6789"]');
await a.click('.modal button:text("Save")');
await a.waitForSelector('.modal button:text("New agent")');

const sessions = [];
const know = http.createServer(async (req, res) => {
  let body = '';
  for await (const part of req) body += part;
  if (req.url === '/api/traces') sessions.push(JSON.parse(body));
  res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(req.url === '/api/me'
    ? { email: 'agents@acme.test', role: 'member', kind: 'bot' } : { id: 'abc', grants: ['ann@acme.test'], team: false }));
});
await new Promise(r => know.listen(0, '127.0.0.1', r));
know.unref(); // so it doesn't keep this test from ending
await a.click('.modal button:text("Save sessions to OpenKnow")');
await a.fill('input[name=url]', `http://127.0.0.1:${know.address().port}`);
await a.fill('input[name=token]', 'okt_test_0123456789');
await a.click('.modal button:text("Connect")');
await a.waitForSelector('.modal .error:has-text("add at least one reader")');
await a.fill('textarea[name=readers]', 'ann@acme.test');
await shot(a, 'openknow');
await a.click('.modal button:text("Connect")');
await a.click('.modal button:text("Edit")');
await a.check('input[name=openknow]');
await a.click('.modal button:text("Save")');
await a.waitForSelector('.modal .people:has-text("saved to OpenKnow")');
step('connected OpenKnow and turned it on for the agent');
await a.click('.modal button:text("Edit")');
await a.click('.modal button[title="Remove connection"]');
await a.click('.modal button:text("Save")');
await a.waitForSelector('.modal button:text("New agent")');
await a.click('.modal button:text("Edit")');
await a.waitForSelector('.modal button:text("Connect an app")');
if (await a.locator('.connection').count()) throw new Error('the connection is still there');
await a.click('.modal button:text("Cancel")');
await a.click('.modal button[title=Close]');
step('connected an app: a wrong token is caught, the right one is kept, and it can be removed');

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
const report = (steps) => runner(`/tasks/${task.id}/sync`, { after: task.inputs[0].id, progress: '2 steps: ls', steps });
await report([{ seq: 1, kind: 'thought', output: 'I should count' }]);
await a.waitForSelector('.work .step.thought:has-text("I should count")');
await report([{ seq: 1, kind: 'thought', output: 'I should count the files.' }, { seq: 2, kind: 'tool', title: 'List files', input: 'ls | wc -l', status: 'in_progress' }]);
await a.waitForSelector('.step.thought:has-text("count the files.")');
await a.click('.step.tool summary:has-text("List files")');
await a.waitForSelector('.step.tool pre:has-text("ls | wc -l")');
await report([{ seq: 2, kind: 'tool', title: 'List files', input: 'ls | wc -l', output: '12', status: 'completed' }]);
await a.waitForSelector('.step.tool[open]:has-text("✓") pre:text-is("12")'); // still open
await shot(a, 'agent-steps');
step('its thoughts, steps and their output show up live');
await runner(`/tasks/${task.id}/answer`, { turn: 1, text: 'There are 12 files.' });
await runner(`/tasks/${task.id}/finish`, { after: task.inputs[0].id, state: 'done', summary: '5s, 2 steps' });
await a.waitForSelector('.msg:has-text("Finished (5s, 2 steps)")');
await a.waitForSelector('.msg:has-text("There are 12 files.")');
await a.waitForSelector('.work a:text("On OpenKnow")');
if (sessions[0].grants.join() !== 'ann@acme.test' || !JSON.stringify(sessions[0].trace).includes('List files')) throw new Error('saved ' + JSON.stringify(sessions));
await shot(a, 'agent-task');
step('a mention started a task; progress and the answer appeared');

if (await a.locator('.work .stop:visible').count()) throw new Error('a finished task can be stopped');
await a.reload();
await a.click('.conv.channel:has-text("general")');
await a.click('.work button:text("Show steps")');
await a.waitForSelector('.step.tool:has-text("List files")');
await send(a, `@${agent} count them again`);
await a.waitForSelector('.msg:has-text("Waiting to start")');
const second = await runner('/claim');
await a.waitForSelector('.msg:has-text("Starting…")');
await a.locator('.work .stop:visible').click();
await a.waitForSelector('.msg:has-text("Stopping…") .stop:disabled');
if (!(await runner(`/tasks/${second.id}/sync`, { after: second.inputs[0].id })).stop) throw new Error('the runner was not told to stop');
await runner(`/tasks/${second.id}/finish`, { after: second.inputs[0].id, state: 'stopped', summary: '3s' });
await a.waitForSelector('.msg:has-text("Stopped (3s)")');
if (await a.locator('.work .stop:visible').count()) throw new Error('a stopped task can be stopped');
await shot(a, 'agent-stopped');
step('steps are still there after a reload, and the Stop button stops a task');

await send(a, `@${agent} once more`);
await a.waitForSelector('.msg:has-text("Waiting to start")');
const third = await runner('/claim');
await a.waitForSelector('.msg:has-text("Starting…")');
await a.waitForTimeout(1300); // the cache saves within a second
await a.reload();
await a.click('.conv.channel:has-text("general")');
await a.waitForSelector('.msg:has-text("Starting…") .work button:text("Hide steps")');
await a.locator('.work .stop:visible').waitFor();
await a.waitForTimeout(1300);
await a.goto('about:blank');
await runner(`/tasks/${third.id}/finish`, { after: third.inputs[0].id, state: 'done', summary: '1s' });
await a.goto(URL);
await a.click('.conv.channel:has-text("general")');
await a.waitForSelector('.msg:has-text("Finished (1s)") .work button:text("Show steps")');
if (await a.locator('.work .stop:visible').count()) throw new Error('a task that finished while away can be stopped');
step('a reload shows whether an agent is still working, not what the cache remembers');

await a.click('.section.ws button[title="AI agents"]');
await a.click('.modal button:text("Edit")');
await a.click('.modal button:text("Remove agent")');
await a.click('.modal button:text("Really remove?")');
await a.waitForSelector('.modal button:text("New agent")');
if (await a.locator('.modal .people li').count()) throw new Error('agent still listed');
await a.click('.modal summary:text("Removed agents")');
await a.waitForSelector('.modal .removed:has-text("Tasks: 3. Removed")');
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
