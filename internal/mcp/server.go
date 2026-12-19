package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Server answers MCP requests. It holds no tool list: every tools/list call asks
// the host, which is what keeps the adapter free of hardcoded action names.
type Server struct {
	host    Host
	name    string
	version string
}

// New builds a server bound to one host adapter.
func New(host Host, name, version string) *Server {
	return &Server{host: host, name: name, version: version}
}

// Handle processes one JSON-RPC message and returns the response bytes. A
// notification yields nil, which the transport answers with an empty body.
func (s *Server) Handle(ctx context.Context, raw []byte) []byte {
	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return mustMarshal(Response{JSONRPC: "2.0", Error: &Error{
			Code: CodeParseError, Message: "parse error",
		}})
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return mustMarshal(Response{JSONRPC: "2.0", ID: req.ID, Error: &Error{
			Code: CodeInvalidRequest, Message: "invalid request",
		}})
	}
	isNotification := len(req.ID) == 0

	switch req.Method {
	case "initialize":
		return s.reply(req, map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.name, "version": s.version},
		})
	case "notifications/initialized", "notifications/cancelled":
		return nil
	case "ping":
		return s.reply(req, map[string]any{})
	case "tools/list":
		tools, err := s.host.Tools(ctx)
		if err != nil {
			return s.fail(req, CodeInternalError, err.Error())
		}
		if tools == nil {
			tools = []Tool{}
		}
		return s.reply(req, map[string]any{"tools": tools})
	case "tools/call":
		return s.callTool(ctx, req)
	default:
		if isNotification {
			return nil
		}
		return s.fail(req, CodeMethodNotFound, "method not found: "+req.Method)
	}
}

func (s *Server) callTool(ctx context.Context, req Request) []byte {
	var body struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &body); err != nil {
		return s.fail(req, CodeInvalidParams, "params: "+err.Error())
	}
	if body.Name == "" {
		return s.fail(req, CodeInvalidParams, "name is required")
	}
	out, err := s.host.Call(ctx, body.Name, body.Arguments)
	if err != nil {
		// A failed tool is a result, not a protocol error: the model needs to
		// read what went wrong and try something else.
		return s.reply(req, ToolResult{
			Content: textContent(map[string]any{"status": "failed", "wording": err.Error()}),
			IsError: true,
		})
	}
	return s.reply(req, ToolResult{Content: textContent(out)})
}

func (s *Server) reply(req Request, result any) []byte {
	return mustMarshal(Response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func (s *Server) fail(req Request, code int, msg string) []byte {
	return mustMarshal(Response{JSONRPC: "2.0", ID: req.ID, Error: &Error{Code: code, Message: msg}})
}

func mustMarshal(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"encode failed"}}`)
	}
	return raw
}

// ErrUnknownTool is returned by a host that does not know the requested name.
var ErrUnknownTool = errors.New("unknown tool")

// SchemaFromParams builds a JSON schema from a flat parameter list.
// Supports primitive types, typed arrays (e.g. "string[]"), and union types (e.g. "string|array").
func SchemaFromParams(params []Param) map[string]any {
	props := map[string]any{}
	required := make([]string, 0, len(params))
	for _, p := range params {
		prop := schemaForType(p.Type)
		if p.Desc != "" {
			prop["description"] = p.Desc
		}
		props[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// Param is one tool parameter as the action layer describes it.
type Param struct {
	Name     string
	Type     string
	Required bool
	Desc     string
}

func schemaForType(raw string) map[string]any {
	t := strings.TrimSpace(raw)
	if strings.Contains(t, "|") {
		parts := strings.Split(t, "|")
		branches := make([]map[string]any, 0, len(parts))
		seen := make(map[string]bool, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			sub := schemaForType(part)
			key, _ := json.Marshal(sub)
			if seen[string(key)] {
				continue
			}
			seen[string(key)] = true
			branches = append(branches, sub)
		}
		if len(branches) == 1 {
			return branches[0]
		}
		if len(branches) > 1 {
			return map[string]any{"anyOf": branches}
		}
	}
	if strings.HasSuffix(t, "[]") {
		elem := strings.TrimSpace(strings.TrimSuffix(t, "[]"))
		return map[string]any{
			"type":  "array",
			"items": schemaForType(elem),
		}
	}
	return map[string]any{"type": jsonType(t)}
}

// jsonType folds the action layer's loose type words onto JSON schema types.
func jsonType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "integer", "int", "int32", "int64":
		return "integer"
	case "number", "float", "float64":
		return "number"
	case "boolean", "bool":
		return "boolean"
	case "array":
		return "array"
	case "object":
		return "object"
	default:
		return "string"
	}
}

// ToolFromDoc is a convenience for hosts: it builds one tool from a flat action
// description without importing this package's callers.
func ToolFromDoc(name, summary, category, returns string, params []Param) Tool {
	desc := summary
	if category != "" {
		desc = fmt.Sprintf("%s (%s)", summary, category)
	}
	if returns != "" {
		desc += "; returns " + returns
	}
	return Tool{Name: name, Description: desc, InputSchema: SchemaFromParams(params)}
}
