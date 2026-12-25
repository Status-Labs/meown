# AI agents

`meown-runner` runs AI agents, each task in its own container. It's meant for a server of its own,
apart from the Meown server. **This is a prototype:** it runs one task from the command line and
isn't connected to Meown yet.

| Agent | Providers |
| --- | --- |
| `opencode` ([OpenCode](https://opencode.ai)) | `openrouter`, `anthropic`, `openai` |
| `claude` ([Claude Code](https://code.claude.com)) | `anthropic` |
| `codex` ([Codex](https://developers.openai.com/codex)) | `openai` |

## Try it
Needs Go and rootless Podman.

```sh
make agent-images                                      # build the agents' containers
export MEOWN_AGENT_RUNTIME=$(scripts/agent-gvisor.sh)  # download gVisor and use it
make agent-runner                                      # build bin/meown-runner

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
- **[gVisor](https://gvisor.dev)** keeps the agent's commands away from the server's kernel. Run
  without root, it can't enforce the memory and CPU limits; on a server they need to be on.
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

## Not done yet
- Connecting to Meown: a task queue, progress in the chat, creating agents in the web app
- Surviving restarts: if the runner stops, its tasks stop. Their files stay
- Disk limits, and cleaning up after a runner crash
- Counting tokens and cost
