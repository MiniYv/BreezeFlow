package mcp

import (
	"context"
	"encoding/json"
	"fmt"
)

// Executor runs one OneBot action and returns its JSON result. The manager
// satisfies it; this file keeps the adapter free of that import.
type Executor interface {
	ExecuteAction(ctx context.Context, instanceID string, raw []byte) (map[string]any, error)
}

// OneBot adapts an Executor to the MCP tool surface. The catalog is read from
// the bf_list_actions action on every call: adding an action to the runtime adds
// a tool here with no code change.
type OneBot struct {
	exec       Executor
	instanceID string
}

// NewOneBot binds the adapter to one instance.
func NewOneBot(exec Executor, instanceID string) *OneBot {
	return &OneBot{exec: exec, instanceID: instanceID}
}

// Tools asks the runtime for its action catalog and converts every entry.
func (o *OneBot) Tools(ctx context.Context) ([]Tool, error) {
	body, err := o.exec.ExecuteAction(ctx, o.instanceID,
		[]byte(`{"action":"bf_list_actions","params":{}}`))
	if err != nil {
		return nil, fmt.Errorf("list actions: %w", err)
	}
	catalog, err := catalogOf(body)
	if err != nil {
		return nil, err
	}
	tools := make([]Tool, 0, len(catalog))
	for _, entry := range catalog {
		params := make([]Param, 0, len(entry.Params))
		for _, p := range entry.Params {
			params = append(params, Param{Name: p.Name, Type: p.Type, Required: p.Required, Desc: p.Desc})
		}
		tools = append(tools, ToolFromDoc(entry.Name, entry.Summary, entry.Category, entry.Returns, params))
	}
	return tools, nil
}

// Call forwards one tool invocation as the matching OneBot action.
func (o *OneBot) Call(ctx context.Context, name string, args json.RawMessage) (map[string]any, error) {
	if name == "" {
		return nil, ErrUnknownTool
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	// An empty argument object must still be an object; a missing one would make
	// the action layer reject the request as malformed.
	if len(args) > 0 && args[0] != '{' {
		return nil, fmt.Errorf("arguments must be an object")
	}
	payload := make([]byte, 0, len(args)+32)
	payload = append(payload, `{"action":`...)
	nameJSON, err := json.Marshal(name)
	if err != nil {
		return nil, err
	}
	payload = append(payload, nameJSON...)
	payload = append(payload, `,"params":`...)
	payload = append(payload, args...)
	payload = append(payload, '}')
	return o.exec.ExecuteAction(ctx, o.instanceID, payload)
}

// actionEntry is one catalog row as bf_list_actions renders it.
type actionEntry struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Summary  string `json:"summary"`
	Returns  string `json:"returns"`
	Params   []struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Required bool   `json:"required"`
		Desc     string `json:"desc"`
	} `json:"params"`
}

func catalogOf(body map[string]any) ([]actionEntry, error) {
	raw, ok := body["data"]
	if !ok {
		return nil, fmt.Errorf("catalog: response has no data")
	}
	data, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("catalog: data is not an object")
	}
	list, ok := data["actions"]
	if !ok {
		return nil, fmt.Errorf("catalog: data has no actions")
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	var out []actionEntry
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	return out, nil
}
