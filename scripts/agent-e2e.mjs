// Runs the whole path: a Meown server, an agent runner and real agents in gVisor containers,
// with a fake model provider. See `make agent-e2e`; settings come from scripts/agent-e2e.sh.
import assert from "node:assert/strict";
import http from "node:http";

const base = process.env.MEOWN_URL + "/api/v1";
const sfx = Date.now().toString(36); // so it can run again on the same server
let token;
async function call(method, path, body) {
  const res = await fetch(base + path, { method, headers: { "Content-Type": "application/json", ...(token && { Authorization: "Bearer " + token }) },
    body: body && JSON.stringify(body) });
  const text = await res.text();
  assert(res.ok, `${method} ${path}: ${res.status} ${text}`);
  return text && JSON.parse(text);
}
({ token } = await call("POST", "/auth/signup", { username: "owner_" + sfx, password: "password1" }));
const ws = await call("POST", "/workspaces", { name: "Acme" });

// Another app, with an MCP server that has one tool.
const added = [];
const app = http.createServer(async (req, res) => {
  if (req.headers.authorization !== "Bearer app-token-0123456789") return res.writeHead(401).end();
  if (req.method !== "POST") return res.writeHead(405).end();
  let body = "";
  for await (const c of req) body += c;
  const { id, method, params } = JSON.parse(body);
  if (id === undefined) return res.writeHead(202).end();
  if (method === "tools/call") added.push(params.arguments.title);
  const result = {
    initialize: { protocolVersion: params?.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: "tasks", version: "1" } },
    "tools/list": { tools: [{ name: "add_task", description: "Add a task.", inputSchema: { type: "object", properties: { title: { type: "string" } }, required: ["title"] } }] },
    "tools/call": { content: [{ type: "text", text: "added TSK-1" }] },
  }[method] ?? {};
  res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", id, result }));
});
await new Promise((r) => app.listen(0, "127.0.0.1", r));
const connections = [{ name: "tasks", url: `http://127.0.0.1:${app.address().port}/mcp`, token: "app-token-0123456789" }];

async function agent(name, kind, provider, extra) {
  const username = `${name}_${sfx}`;
  const a = await call("POST", `/workspaces/${ws.id}/agents`, { username, agent: kind, provider, model: "test-model", api_key: "fake-key-0123456789", ...extra });
  const dm = await call("POST", "/dms", { username });
  let seen = 0;
  const said = async () => (await call("GET", `/conversations/${dm.id}/messages`)).messages.filter((m) => m.author_id === a.id);
  const until = async (re, secs = 60) => {
    let all = [];
    for (let i = 0; i < secs * 5; i++) {
      all = (await said()).filter((m) => m.id > seen);
      const m = all.find((m) => re.test(m.body));
      if (m) return m;
      await new Promise((r) => setTimeout(r, 200));
    }
    assert.fail(`${username}: no ${re} in ${JSON.stringify(all.map((m) => m.body))}`);
  };
  const next = async () => { seen = Math.max(seen, ...(await said()).map((m) => m.id)); };
  return { id: a.id, username, say: (body) => call("POST", `/conversations/${dm.id}/messages`, { body }), until, next };
}

async function basics(username, kind, provider) {
  const name = username.replace("_dev", "");
  const a = await agent(username, kind, provider, { instructions: "Be brief.", connections });
  await a.say("RUN: echo made-by-$((40+2)) | tee note.txt");
  await a.until(/made-by-42/);
  await a.until(/^Finished \(\d+s, 1 step\)$/);
  await a.next();
  await a.say("RUN: cat note.txt; env | grep -c fake-key"); // a new task keeps the files, and has no key
  await a.until(/made-by-42\s+0/);
  await a.until(/^Finished/);
  await a.next();
  await a.say(`TOOL: from ${username}`); // uses the connected app
  await a.until(/added TSK-1/);
  await a.until(/^Finished/);
  assert(added.includes(`from ${username}`), JSON.stringify(added));
  await a.next();
  await a.say("RUN: echo likes-tea-$((40+2)) > notes.md");
  await a.until(/^Finished/);
  await a.next();
  await a.say("NOTES: ?"); // its notes come with the next task
  await a.until(/likes-tea-42/);
  await a.until(/^Finished/);
  // A task on a project's board: giving it to the agent starts it, and it closes the task itself.
  const project = await call("POST", `/workspaces/${ws.id}/projects`, { key: name.toUpperCase(), name, bot_ids: [a.id] });
  const path = `/projects/${project.id}/tasks`;
  await call("POST", path, { title: "Close this", body: `CLOSE: ${project.key}-1`, assignee: a.username });
  for (let i = 0; ; i++) {
    const { task, history } = await call("GET", path + "/1");
    if (task.status === "done") {
      assert.deepEqual(history.map((h) => [h.actor.username, h.change.status[1]]), [[a.username, "doing"], [a.username, "done"]]);
      break;
    }
    assert(i < 300, `${username} left its task ${task.status}`);
    await new Promise((r) => setTimeout(r, 200));
  }
  console.log("ok", username, kind, provider);
  return a;
}

await Promise.all([
  basics("open", "opencode", "openrouter").then(async (a) => {
    await a.next();
    await a.say("SLOW: 60");
    await a.until(/^Working/);
    await a.say("stop");
    await a.until(/^Stopped \(/, 30);
    await a.next();
    await a.say("SLOW: 4");
    await a.until(/^Working/);
    await a.say("RUN: echo follow-$((1+1))");
    await a.until(/follow-2/);
    await a.until(/^Finished/);
    console.log("ok stop and follow-up");
  }),
  basics("claude_dev", "claude", "anthropic"),
  basics("codex_dev", "codex", "openai"),
  agent("badkey", "opencode", "openrouter", { api_key: "wrong-key-0123456789" }).then(async (a) => {
    await a.say("hello");
    const m = await a.until(/^Failed/);
    assert(!m.body.includes("{") && !m.body.includes("wrong-key"), m.body);
    console.log("ok wrong key:", m.body);
  }),
]);
app.close();
app.closeAllConnections();
