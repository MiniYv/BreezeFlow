// Package mcp implements the Model Context Protocol server side: JSON-RPC 2.0
// over HTTP, tool discovery and tool invocation for OneBot actions.
//
// The layer is deliberately thin: it knows nothing about which actions exist.
// It asks the host for the current catalog every time tools/list is called, so
// a new OneBot action becomes a new MCP tool without touching this package.
package mcp

import (
	"context"
	"encoding/json"
)

// JSON-RPC 2.0 error codes used by the protocol.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// ProtocolVersion is the MCP revision this server speaks.
const ProtocolVersion = "2025-06-18"

// Request is one JSON-RPC request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is one JSON-RPC response. ID is echoed verbatim so a client can pair
// it with its request without caring about the id shape.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is a JSON-RPC error object.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Tool is one entry of tools/list.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolResult is the payload of tools/call.
type ToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// Content is one block of a tool result.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// Host supplies the catalog and executes a tool call. Implementations adapt the
// OneBot action layer; this package never imports it.
type Host interface {
	// Tools returns the tool surface as of now.
	Tools(ctx context.Context) ([]Tool, error)
	// Call runs one tool with raw JSON arguments and returns a JSON-able body.
	Call(ctx context.Context, name string, args json.RawMessage) (map[string]any, error)
}

// textContent wraps a JSON body as one text content block.
func textContent(body any) []Content {
	raw, err := json.Marshal(body)
	if err != nil {
		raw = []byte(`{"error":"result not serialisable"}`)
	}
	return []Content{{Type: "text", Text: string(raw)}}
}
