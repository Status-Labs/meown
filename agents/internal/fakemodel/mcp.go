package fakemodel

import (
	"encoding/json"
	"net/http"
	"sync"
)

// App is a stand-in for another app's MCP server, with one tool, add_task.
type App struct {
	Token string // requests without this token are refused

	mu      sync.Mutex
	Tasks   []string
	Refused int
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+a.Token {
		a.Refused++
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req struct {
		ID     any
		Method string
		Params struct {
			ProtocolVersion string
			Name            string
			Arguments       struct{ Title string }
		}
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.ID == nil { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any = obj{}
	switch req.Method {
	case "initialize":
		result = obj{"protocolVersion": req.Params.ProtocolVersion, "capabilities": obj{"tools": obj{}}, "serverInfo": obj{"name": "tasks", "version": "1"}}
	case "tools/list":
		result = obj{"tools": []any{obj{"name": "add_task", "description": "Add a task.",
			"inputSchema": obj{"type": "object", "properties": obj{"title": obj{"type": "string"}}, "required": []string{"title"}}}}}
	case "tools/call":
		a.Tasks = append(a.Tasks, req.Params.Arguments.Title)
		result = obj{"content": []any{obj{"type": "text", "text": "added TSK-1 " + req.Params.Arguments.Title}}}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(obj{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

// Added returns the tasks added so far.
func (a *App) Added() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.Tasks...)
}
