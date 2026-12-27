package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	specOnce sync.Once
	specJSON []byte
)

// openapi serves an OpenAPI 3.1 description built from the route table and the Go types
// the handlers read and write, so agents and generated clients see exactly what runs.
func (a *API) openapi(w http.ResponseWriter, r *http.Request) {
	specOnce.Do(func() { specJSON, _ = json.MarshalIndent(a.Spec(), "", "  ") })
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(specJSON)
}

var pathParamRE = regexp.MustCompile(`\{(\w+)\}`)

// Spec builds the OpenAPI document.
func (a *API) Spec() map[string]any {
	g := &schemaGen{components: map[string]any{}}
	errorRef := g.schema(reflect.TypeOf(errorBody{}))
	paths := map[string]map[string]any{}
	for _, rt := range a.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		op := map[string]any{"summary": rt.summary, "operationId": operationID(method, path)}
		var params []any
		for _, m := range pathParamRE.FindAllStringSubmatch(path, -1) {
			typ := "string"
			if m[1] == "id" || strings.HasSuffix(m[1], "_id") {
				typ = "integer"
			}
			params = append(params, map[string]any{"name": m[1], "in": "path", "required": true, "schema": map[string]any{"type": typ}})
		}
		for _, q := range rt.query {
			params = append(params, map[string]any{"name": q.name, "in": "query", "description": q.desc, "schema": map[string]any{"type": "string"}})
		}
		if params != nil {
			op["parameters"] = params
		}
		switch rt.body.(type) {
		case nil:
		case rawBody:
			op["requestBody"] = map[string]any{"required": true, "content": map[string]any{
				"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}
		default:
			op["requestBody"] = map[string]any{"required": true, "content": map[string]any{
				"application/json": map[string]any{"schema": g.schema(reflect.TypeOf(rt.body))}}}
		}
		status := rt.status
		if status == 0 {
			status = 200
		}
		ok := map[string]any{"description": http.StatusText(status)}
		if rt.resp != nil {
			ok["content"] = map[string]any{"application/json": map[string]any{"schema": g.schema(reflect.TypeOf(rt.resp))}}
		}
		op["responses"] = map[string]any{
			strconv.Itoa(status): ok,
			"default": map[string]any{"description": `Error: {"error": {"code", "message"}}`,
				"content": map[string]any{"application/json": map[string]any{"schema": errorRef}}},
		}
		switch rt.auth {
		case authNone:
			op["security"] = []any{}
		case authSession:
			op["description"] = "Requires a session token (from login), not an API token."
		case authRunner:
			op["description"] = "For agent runners: requires the server's runner token (MEOWN_RUNNER_TOKEN)."
		}
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][strings.ToLower(method)] = op
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "Meown API",
			"version": "1",
			"description": "Chat API used by the Meown apps, the CLI, bots and AI agents. Authenticate with " +
				"`Authorization: Bearer <token>`: a session token from /auth/login, or an API token from /tokens " +
				"(scopes: read = GET only, write = everything else). Errors are {\"error\": {\"code\", \"message\"}}; " +
				"branch on code. Live events: GET /api/v1/events (WebSocket) sends {\"type\", \"data\"}.",
		},
		"servers":    []any{map[string]any{"url": "/"}},
		"security":   []any{map[string]any{"bearer": []any{}}},
		"paths":      paths,
		"components": map[string]any{"schemas": g.components, "securitySchemes": map[string]any{"bearer": map[string]any{"type": "http", "scheme": "bearer"}}},
	}
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// operationID turns "POST /api/v1/conversations/{id}/messages" into "post_conversations_id_messages".
func operationID(method, path string) string {
	p := strings.NewReplacer("/api/v1/", "", "{", "", "}", "", "/", "_", ".", "_").Replace(path)
	return strings.ToLower(method) + "_" + p
}

type schemaGen struct{ components map[string]any }

var timeType = reflect.TypeOf(time.Time{})

// schema returns a JSON Schema for t; named structs become shared components.
func (g *schemaGen) schema(t reflect.Type) map[string]any {
	switch {
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t.Kind() == reflect.Pointer:
		s := g.schema(t.Elem())
		return map[string]any{"anyOf": []any{s, map[string]any{"type": "null"}}}
	case t.Kind() == reflect.Slice:
		return map[string]any{"type": "array", "items": g.schema(t.Elem())}
	case t.Kind() == reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": g.schema(t.Elem())}
	case t.Kind() == reflect.String:
		return map[string]any{"type": "string"}
	case t.Kind() == reflect.Bool:
		return map[string]any{"type": "boolean"}
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
		return map[string]any{"type": "integer"}
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		return map[string]any{"type": "number"}
	case t.Kind() == reflect.Struct:
		name := t.Name()
		if name != "" && t.PkgPath() != "" {
			if _, ok := g.components[name]; !ok {
				g.components[name] = nil // reserve, for recursive types
				g.components[name] = g.object(t)
			}
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
		return g.object(t)
	}
	return map[string]any{}
}

func (g *schemaGen) object(t reflect.Type) map[string]any {
	props := map[string]any{}
	var required []string
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := f.Tag.Get("json")
			if f.Anonymous && tag == "" {
				walk(f.Type) // embedded struct: its fields are inlined in JSON
				continue
			}
			if !f.IsExported() || tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if name == "" {
				name = f.Name
			}
			props[name] = g.schema(f.Type)
			if !strings.Contains(opts, "omitempty") && f.Type.Kind() != reflect.Pointer {
				required = append(required, name)
			}
		}
	}
	walk(t)
	s := map[string]any{"type": "object", "properties": props}
	if required != nil {
		s["required"] = required
	}
	return s
}
