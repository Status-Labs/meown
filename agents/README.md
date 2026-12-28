# AI agents

People in Meown can give work to AI agents. `meown-runner` does that work, each task in its own
container. It's meant for a server of its own, apart from the Meown server: it asks Meown for tasks,
so it needs no public address and no access to the database.

| Agent | Providers |
| --- | --- |
| `opencode` ([OpenCode](https://opencode.ai)) | `openrouter`, `anthropic`, `openai` |
| `claude` ([Claude Code](https://code.claude.com)) | `anthropic` |
| `codex` ([Codex](https://developers.openai.com/codex)) | `openai` |

## Using agents
A workspace owner opens **AI agents** next to the workspace's name and creates one: the agent, its
provider and model, an API key, and instructions. Then any member can:

- **Give it a task:** message it directly, or mention it (`@name`) in a channel it's in. A reply to
  one of its messages works too. Guests can't.
- **Add to the task** by writing to it again while it works.
- **Watch it work:** its thoughts, the tools it uses and what they answer show up live under its
  progress message. Members can see them for 90 days; guests can't.
- **Stop it** with the Stop button there, or by writing "stop" (in a channel, "@name stop").

One message shows its progress; its answer comes as a new one. It works on one task at a time in each
conversation, and keeps its files there for the next task. With a task, it gets the last 20 messages
and its own notes: each agent keeps a `notes.md` in each conversation with what it wants to remember.
Ask it what's in its notes, or to change them. Everyone in the conversation shares them.

### Connecting other apps
An agent can use any app that has an MCP server (Streamable HTTP) and takes a token, such as
[Shyup](https://github.com/Status-Labs/shyup). In the agent's settings, choose **Connect an app** and enter
a name, the app's MCP address (often ending in `/mcp`) and a token. Meown tries it when you save.

Everyone who can give the agent tasks can use the app through it, so give each agent its own token
with as few rights as possible. Like the API key, the token is added outside the container, so the
agent never sees it. Apps that need a browser sign-in (OAuth) aren't supported yet.

Meown keeps the API key and the apps' tokens encrypted, with a key made from `MEOWN_SECRET`, and never shows them again. If
that secret changes, owners have to enter them again.

## Run it
Needs Go and rootless Podman. Give the server and the runner the same token:

```sh
make agent-images                                      # build the agents' containers
export MEOWN_AGENT_RUNTIME=$(scripts/agent-gvisor.sh)  # download gVisor and use it
make agent-runner                                      # build bin/meown-runner

export MEOWN_RUNNER_TOKEN=$(openssl rand -hex 32)      # also set this for meown-server
MEOWN_URL=http://127.0.0.1:8080 bin/meown-runner serve
```

`-max` is how many tasks run at once (2). An agent's files can take 2 GB in each conversation
(`-disk`); a task that goes over ends. Files unused for 30 days (`-keep`) are removed, or sooner if
less than 5 GB of disk is free; notes stay for a year. Run one `serve` per machine. Whoever has the runner token
can collect tasks and their API keys, so guard it like the database password.

### On NixOS
```nix
{
  imports = [ inputs.meown.nixosModules.runner ];
  services.meown-runner = {
    enable = true;
    url = "https://chat.example.com";
    environmentFile = "/run/secrets/runner_env"; # MEOWN_RUNNER_TOKEN=...
  };
}
```
This builds the agents' containers on the server, which takes a few minutes the first time and when
they change. `nix/runner-module.nix` has the other options.

## One task from the command line

```sh
export MEOWN_AGENT_KEY=...    # your provider's API key; give it a low spending limit
bin/meown-runner run -agent opencode -provider openrouter -model <model> "Write a haiku to cat.txt"
```

Lines you type afterwards are follow-ups. Ctrl+C stops what the agent is doing; Ctrl+C again ends
the task. `-time 8h` sets the longest it may run, and `-h` lists the other options. The task's files
stay in `tasks/<date>/work`.

Without a key: run `go run ./cmd/fake-model` here, then see its comment for how to use it.

## How it works
```
meown-runner -- stdin/stdout (ACP) --> container: agent-bridge > the agent
     +-- gateway <---- unix socket ----------+
             +-- /model/...  > the model provider, adding the API key
             +-- /mcp/<name> > a connected app, adding its token
             +-- web proxy   > public addresses only, ports 80 and 443
```

- **ACP** ([Agent Client Protocol](https://agentclientprotocol.com)) is a common way to control
  coding agents. OpenCode speaks it; Claude Code and Codex use an adapter in their image. A new
  agent is an entry in `internal/runner/agents.go` and an image in `images/Containerfile`.
- **The API key stays out of the container.** The gateway adds it to model requests, and only
  allows the paths that run models, so an agent can't use it to manage your account. An agent can
  still spend money while it runs: set a spending limit on the key.
- **The container has no network.** Its only way out is the gateway's socket. Tools that ignore
  `HTTPS_PROXY`, and anything that isn't HTTP (such as git over SSH), don't work.
- **An agent can send whatever it can read to any public website.** Only give a task files you'd
  accept leaving the server.
- **[gVisor](https://gvisor.dev)** keeps the agent's commands away from the server's kernel. It runs
  without root, so it can't set memory and CPU limits itself; with `-cgroups`, the runner does. That
  needs a systemd service with `Delegate=yes`, which the NixOS module sets up.
- **A task that uses too much memory ends**, without touching the others.
- **Agents never ask permission** for their actions. The container is the boundary.

## Paying for models
Use an **API key** from OpenRouter (one key, many models, and a spending limit per key), Anthropic
or OpenAI. You pay the provider directly.

### Subscriptions (not supported yet)
Claude and ChatGPT subscriptions come with limits you should know before relying on them for
agents. This is our reading of the providers' pages in December 2026; their terms decide.

**Claude (Pro, Max, Ultra)**
- You must sign in yourself, through Anthropic's own sign-in, in the unmodified Claude Code
  program. Meown can't offer a Claude login, store your login, or use your plan on your behalf.
- Plan limits assume ordinary use by one person. Don't use your plan for an agent others use.
- See Anthropic's [legal terms](https://code.claude.com/docs/en/legal-and-compliance).

**ChatGPT (with Codex)**
- OpenAI recommends API keys for automated work.
- One sign-in can't be shared by tasks that run at the same time or on several machines.
- OpenAI's docs for using ChatGPT plans in other apps cover open-source and locally hosted apps. A
  paid or remotely hosted app, such as chat.meown.io, has to ask OpenAI first.
- See OpenAI's pages on [signing in](https://learn.chatgpt.com/docs/auth),
  [automation](https://learn.chatgpt.com/docs/auth/ci-cd-auth) and
  [plans in other apps](https://developers.openai.com/siwc/token-sharing-open-source).

**Both**
- The sign-in has to be inside the container, where the agent's commands can read it. An API key
  doesn't have this problem.
- So when we add them, subscription agents will be for their owner only, one task at a time.

## Tests
`make agent-test` runs the real agents in containers against a fake model, with no key: a shell
command, progress, follow-ups, stopping, and attempts to find the key or reach private addresses.
`make agent-e2e` runs them through a whole Meown server.

## Not done yet
- Surviving restarts: if the runner stops, its tasks stop. Their files stay, and a message to the
  agent starts a new task with them, but it doesn't remember the conversation beyond those 20 messages
- Sending an agent attachments, or getting files back from it
- Counting tokens and cost
