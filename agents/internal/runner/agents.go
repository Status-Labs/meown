package runner

import (
	"encoding/json"
	"fmt"
	"slices"
)

const (
	bridgePort = "8899"
	bridge     = "http://127.0.0.1:" + bridgePort
	modelURL   = bridge + "/model"
	// placeholder stands in for the API key inside the container; the gateway adds the real one.
	placeholder = "meown-gateway-adds-the-key"
)

// appURL is where a connected app's MCP server is inside the container.
func appURL(name string) string { return bridge + "/mcp/" + name }

// Agent is a coding agent that speaks ACP on stdin and stdout in its container image.
type Agent struct {
	Name      string
	Image     string
	Command   []string
	Providers []string
	// env and files point the agent at the gateway. File paths are relative to its home.
	env   func(provider, model string) map[string]string
	files func(provider, model string, apps []string) map[string]string
	// appsInFiles: files sets up the connected apps, not the ACP session.
	appsInFiles bool
}

var Agents = map[string]Agent{
	"opencode": {
		Name: "opencode", Image: "localhost/meown-agent-opencode", Command: []string{"opencode", "acp"},
		Providers:   []string{"openrouter", "anthropic", "openai"},
		appsInFiles: true,
		files: func(provider, model string, apps []string) map[string]string {
			base := modelURL
			if provider == "anthropic" {
				base += "/v1"
			}
			servers := map[string]any{}
			for _, name := range apps {
				// Without code mode, models call the tools directly, which more of them can do well.
				servers[name] = map[string]any{"type": "remote", "url": appURL(name), "oauth": false, "codemode": false}
			}
			return map[string]string{".config/opencode/opencode.json": mustJSON(map[string]any{
				"$schema": "https://opencode.ai/config.json",
				"update":  "disable",
				"model":   provider + "/" + model,
				"mcp":     map[string]any{"servers": servers},
				"providers": map[string]any{provider: map[string]any{
					"settings": map[string]any{"baseURL": base, "apiKey": placeholder},
				}},
			})}
		},
	},
	"claude": {
		Name: "claude", Image: "localhost/meown-agent-claude", Command: []string{"claude-agent-acp"},
		Providers: []string{"anthropic"},
		env: func(_, model string) map[string]string {
			return map[string]string{
				"ANTHROPIC_BASE_URL":                       modelURL,
				"ANTHROPIC_AUTH_TOKEN":                     placeholder,
				"ANTHROPIC_MODEL":                          model,
				"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
				"ENABLE_TOOL_SEARCH":                       "false", // connected apps' tools are there from the start
			}
		},
		files: func(_, _ string, _ []string) map[string]string {
			return map[string]string{".claude/settings.json": mustJSON(map[string]any{
				"skipWebFetchPreflight": true,
				// The container is the boundary, and nobody is there to approve each step.
				"permissions": map[string]any{"defaultMode": "bypassPermissions"},
			})}
		},
	},
	"codex": {
		Name: "codex", Image: "localhost/meown-agent-codex", Command: []string{"codex-acp"},
		Providers: []string{"openai"},
		env: func(_, _ string) map[string]string {
			return map[string]string{"CODEX_API_KEY": placeholder, "NO_BROWSER": "1"}
		},
		files: func(_, model string, _ []string) map[string]string {
			// The container is the sandbox, so Codex's own (which needs kernel features gVisor
			// doesn't offer) is off.
			return map[string]string{".codex/config.toml": fmt.Sprintf(`model = %s
model_provider = "meown"
approval_policy = "never"
sandbox_mode = "danger-full-access"
check_for_update_on_startup = false

[analytics]
enabled = false

[model_providers.meown]
name = "Meown gateway"
base_url = %q
env_key = "CODEX_API_KEY"
wire_api = "responses"
supports_websockets = false
`, mustJSON(model), modelURL)}
		},
	},
}

func (a Agent) supports(provider string) bool { return slices.Contains(a.Providers, provider) }

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
