package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// The spec must describe every route, and every schema reference must resolve.
func TestOpenAPISpecCoversRoutes(t *testing.T) {
	a := &API{}
	b, err := json.Marshal(a.Spec())
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI    string
		Paths      map[string]map[string]json.RawMessage
		Components struct{ Schemas map[string]json.RawMessage }
	}
	json.Unmarshal(b, &spec)
	if spec.OpenAPI != "3.1.0" {
		t.Fatalf("version %q", spec.OpenAPI)
	}
	for _, rt := range a.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		if _, ok := spec.Paths[path][strings.ToLower(method)]; !ok {
			t.Errorf("route %s missing from the spec", rt.pattern)
		}
	}
	for _, ref := range strings.Split(string(b), `"$ref":"#/components/schemas/`)[1:] {
		name := ref[:strings.IndexByte(ref, '"')]
		if spec.Components.Schemas[name] == nil {
			t.Errorf("dangling $ref %s", name)
		}
	}
	msg := string(spec.Components.Schemas["Message"])
	for _, field := range []string{"attachments", "reactions", "reply_to", "edited_at", "client_id"} {
		if !strings.Contains(msg, `"`+field+`"`) {
			t.Errorf("Message schema lacks %s: %s", field, msg)
		}
	}
	send := string(spec.Paths["/api/v1/conversations/{id}/messages"]["post"])
	if !strings.Contains(send, "SendMessageRequest") || !strings.Contains(send, `"201"`) {
		t.Errorf("send message op: %s", send)
	}
}
