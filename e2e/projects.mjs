// Projects: a board, tasks from messages, refs that link, and an AI agent working on a task. This
// test plays the agent runner, like agents.mjs.
import { URL, page, signup, send, step, finish, sfx, shot } from './lib.mjs';

const post = async (path, token, body) => {
  const r = await fetch(`${URL}/api/v1${path}`, { method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (r.status >= 300) throw new Error(`${path}: ${r.status} ${await r.text()}`);
  return r.status === 204 ? null : r.json();
};
const runner = (path, body) => post(`/runner${path}`, 'browser-tests-runner-token-0123456789', { runner: 'e2e' + sfx, ...body });

const [alice, bob, agent] = [`alice${sfx}`, `bob${sfx}`, `helper${sfx}`];
const a = await page('alice');
await signup(a, alice);
await a.click('text=+ New workspace');
await a.fill('.modal input', `Projects ${sfx}`);
await a.click('.modal button.primary');
await a.waitForSelector('.conv.channel:has-text("general")');
const aliceToken = await a.evaluate(() => JSON.parse(localStorage['meown.session']).token);
const ws = (await (await fetch(`${URL}/api/v1/workspaces`, { headers: { Authorization: `Bearer ${aliceToken}` } })).json()).workspaces[0].id;
const invite = await post(`/workspaces/${ws}/invites`, aliceToken, { role: 'member' });
await post(`/workspaces/${ws}/agents`, aliceToken, { username: agent, display_name: 'Helper', agent: 'claude', provider: 'anthropic', model: 'm', api_key: 'sk-ant-0123456789abcdef' });
const b = await page('bob');
await signup(b, bob, `/invite/${invite.code}`);
await b.click('.modal button.primary');
await b.waitForSelector('.conv.channel:has-text("general")');

await a.click('button[title="New project"]:visible');
await a.fill('.modal input[placeholder=WeMail]', 'WeMail');
if (await a.inputValue('.modal input[placeholder=WEM]') !== 'WEM') throw new Error('no key was suggested');
await a.check('.modal .check:has-text("Helper") input');
await shot(a, 'project-form');
await a.click('.modal button:text("Create project")');
await a.waitForSelector('.board h2:has-text("To do")');
await b.waitForSelector('.conv.channel:has-text("WeMail")');
step('created a project; a member sees it at once');

await a.click('.conv.channel:has-text("general")');
await send(a, 'the login page is broken\nit shows a blank screen on phones');
await a.hover('.msg:has-text("login page")');
await a.click('.msg:has-text("login page") button[title="Make a task"]');
if (await a.inputValue('.modal input[name=title]') !== 'the login page is broken') throw new Error('the title should be the first line');
await a.selectOption('.modal select[name=assignee]', bob);
await a.selectOption('.modal select[name=priority]', 'high');
await a.click('.modal button:text("Create task")');
await a.waitForSelector('.task-panel h2:has-text("login page")');
await a.waitForSelector('.task-panel .text:has-text("blank screen")');
await b.waitForSelector('.conv.channel:has-text("WeMail") .badge:text("1")');
step('made a task from a message; the person it was given to is told');

await b.click('.conv.channel:has-text("WeMail")');
await b.waitForSelector('.column:has-text("To do") .card:has-text("login page") .badge');
await b.click('.card:has-text("login page")');
await b.waitForSelector('.msg:has-text("Assigned to @bob")');
await b.waitForSelector('.conv.channel:has-text("WeMail"):not(:has(.badge))');
await b.selectOption('.task-panel select[name=status]', 'doing');
await send(b, 'on it');
await a.waitForSelector('.msg:has-text("on it")');
await a.waitForFunction(() => document.querySelector('.task-panel select[name=status]').value === 'doing');
await a.click('.task-panel summary');
await a.waitForSelector('.task-panel p:has-text("moved it to Doing")');
await shot(a, 'task');
await a.click('.task-panel button:text("Go to the message")');
await a.waitForSelector('.msg.flash:has-text("login page")');
step('comments, status and history show up live, and the task links back to the message');

await send(a, 'see WEM-1, not UTF-8 or NOPE-1.');
await a.waitForSelector('.msg:has-text("see WEM-1") .ref');
const refs = await a.locator('.msg:has-text("see WEM-1") .ref').allTextContents();
if (refs.join() !== 'WEM-1') throw new Error('linked: ' + refs);
await a.click('.msg:has-text("see WEM-1") .ref');
await a.waitForSelector('.task-panel h2:has-text("login page")');
await a.click('.conversation.task button[title=Back]');
await a.waitForSelector('.column:has-text("Doing") .card:has-text("login page")');
await a.dragAndDrop('.card:has-text("login page")', '.column:has-text("Blocked")');
await a.waitForSelector('.column:has-text("Blocked") .card:has-text("login page")');
await b.waitForFunction(() => document.querySelector('.task-panel select[name=status]').value === 'blocked');
step('a ref opens the task; dragging a card moves it for everyone');

await a.click('.board button:text("New task")');
await a.fill('.modal input[name=title]', 'Write a haiku');
await a.click('.modal button:text("Create task")');
await a.click('.column:has-text("To do") .card:has-text("haiku")');
await a.selectOption('.task-panel select[name=assignee]', agent);
await a.waitForSelector('.msg:has-text("Waiting to start") .name:text-is("Helper")'); // they share no channel
await a.click('.conversation.task button[title=Back]');
await a.waitForSelector('.column:has-text("To do") .card:has-text("haiku")');
const t = await runner('/claim', {});
if (!t.context.includes('WEM-2') || !t.tasks_token) throw new Error('the agent was not told about its task');
await a.waitForSelector('.column:has-text("Doing") .card:has-text("haiku")');
await a.click('.card:has-text("haiku")');
await a.waitForSelector('.msg:has-text("Starting…")');
await post('/mcp', t.tasks_token, { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'update_task', arguments: { ref: 'WEM-2', status: 'done' } } });
await runner(`/tasks/${t.id}/answer`, { turn: 1, text: 'Soft paws in the night' });
await runner(`/tasks/${t.id}/finish`, { after: t.inputs.at(-1).id, state: 'done', summary: '2s' });
await a.waitForSelector('.msg:has-text("Soft paws")');
await a.waitForFunction(() => document.querySelector('.task-panel select[name=status]').value === 'done');
await shot(a, 'task-agent');
await a.click('.conversation.task button[title=Back]');
await a.waitForSelector('.column:has-text("Done") .card:has-text("haiku")');
for (const [title, priority] of [['Send receipts by email', 'normal'], ['Dark mode for the inbox', 'low'], ['Rotate the signing keys', 'high']]) {
  await a.click('.board button:text("New task")');
  await a.fill('.modal input[name=title]', title);
  await a.selectOption('.modal select[name=priority]', priority);
  await a.click('.modal button:text("Create task")');
  await a.waitForSelector(`.card:has-text("${title}")`);
}
const first = await a.locator('.column:has-text("To do") .card .title').first().textContent();
if (first !== 'Rotate the signing keys') throw new Error('high priority should come first, not ' + first);
await shot(a, 'board');
step('an agent given a task starts it, reports in the discussion, and finishes it');

await a.click('.card:has-text("Dark mode")');
await a.click('button[title="Edit task"]');
await a.fill('.task-panel input[name=title]', 'Dark mode everywhere');
await a.click('.task-panel button:text("Save")');
await a.waitForSelector('.task-panel h2:has-text("everywhere")');
await a.waitForTimeout(1300); // the cache saves within a second
await a.reload();
await a.waitForSelector('.task-panel h2:has-text("everywhere")');
await a.setViewportSize({ width: 390, height: 780 });
await shot(a, 'task-phone');
await a.click('.conversation.task button[title=Back]');
await a.waitForSelector('.card:has-text("everywhere")');
await shot(a, 'board-phone');
await a.click('.board button[title=Back]');
await a.waitForSelector('.sidebar .conv.channel:has-text("WeMail")');
await shot(a, 'sidebar-phone');
step('editing, reloading an open task, and phones');
await finish();
