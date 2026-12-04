package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

type HTTPOptions struct {
	BaseURL     string
	AccessToken string
	Timeout     time.Duration
}

type httpTransport struct {
	base   string
	token  string
	client *http.Client
	closed atomic.Bool
}

func newHTTPTransport(opt HTTPOptions) (*httpTransport, error) {
	if strings.TrimSpace(opt.BaseURL) == "" {
		return nil, fmt.Errorf("sdk: BaseURL is required")
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &httpTransport{
		base:   strings.TrimRight(opt.BaseURL, "/") + "/",
		token:  opt.AccessToken,
		client: &http.Client{Timeout: timeout},
	}, nil
}

func (t *httpTransport) Call(ctx context.Context, action string, params any) (Response, error) {
	if t.closed.Load() {
		return Response{}, ErrClosed
	}
	body, err := json.Marshal(map[string]any{"action": action, "params": params})
	if err != nil {
		return Response{}, fmt.Errorf("%w: encode request: %v", ErrTransport, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base, bytes.NewReader(body))
	if err != nil {
		return Response{}, fmt.Errorf("%w: build request: %v", ErrTransport, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return Response{}, fmt.Errorf("%w: %v", ErrTransport, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Response{}, fmt.Errorf("%w: read response: %v", ErrTransport, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return Response{}, fmt.Errorf("%w: unauthorized", ErrTransport)
	}
	var out Response
	if err := json.Unmarshal(raw, &out); err != nil {
		return Response{}, fmt.Errorf("%w: decode response: %v", ErrTransport, err)
	}
	return out, nil
}

func (t *httpTransport) Close() error {
	t.closed.Store(true)
	return nil
}
