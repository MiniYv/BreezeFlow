package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrTransport = errors.New("sdk: transport error")
	ErrClosed = errors.New("sdk: client closed")
)

type Response struct {
	Status  string          `json:"status"`
	Retcode int             `json:"retcode"`
	Data    json.RawMessage `json:"data"`
	Wording string          `json:"wording,omitempty"`
	Echo    json.RawMessage `json:"echo,omitempty"`
}

func (r Response) OK() bool { return r.Status == "ok" && r.Retcode == 0 }

type APIError struct {
	Status  string
	Retcode int
	Wording string
	raw     Response
}

func (e *APIError) Error() string {
	if e.Wording != "" {
		return fmt.Sprintf("sdk: action failed retcode=%d: %s", e.Retcode, e.Wording)
	}
	return fmt.Sprintf("sdk: action failed retcode=%d", e.Retcode)
}

func (e *APIError) Response() Response { return e.raw }

func asAPIError(res Response) error {
	if res.OK() {
		return nil
	}
	return &APIError{Status: res.Status, Retcode: res.Retcode, Wording: res.Wording, raw: res}
}

type Status struct {
	Online bool  `json:"online"`
	Good   bool  `json:"good"`
	Time   int64 `json:"time"`
}

type LoginInfo struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

type VersionInfo struct {
	AppName         string `json:"app_name"`
	AppVersion      string `json:"app_version"`
	ProtocolVersion string `json:"protocol_version"`
}

type Message []map[string]any

func Text(text string) Message {
	return Message{{"type": "text", "data": map[string]any{"text": text}}}
}
