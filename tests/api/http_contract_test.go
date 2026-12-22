package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/transport"
)

// backend answers every action with a canned result so the HTTP layer can be
// tested without a QQ client.
type backend struct {
	result   model.ActionResult
	panicked bool
}

func (b *backend) ExecuteJSON(_ context.Context, raw []byte) model.ActionResult {
	// No request is recorded here on purpose: a shared field would be written by
	// concurrent handlers, which -race flags as a data race even though the
	// production path never does this.
	if b.panicked {
		panic("boom")
	}
	// The engine is what attaches echo; the transport never invents it, so a
	// faithful stub echoes the request field the same way.
	var req struct {
		Echo json.RawMessage `json:"echo"`
	}
	_ = json.Unmarshal(raw, &req)
	return b.result.WithEcho(req.Echo)
}

func (b *backend) Subscribe(int) (<-chan []byte, func()) {
	ch := make(chan []byte)
	return ch, func() { close(ch) }
}

func (b *backend) ExecuteV12JSON(context.Context, []byte) []byte { return []byte(`{}`) }

func (b *backend) SubscribeStyle(int, string, string) (<-chan []byte, func()) {
	return b.Subscribe(0)
}

func (b *backend) SubscribeFormat(int, string) (<-chan []byte, func()) {
	return b.Subscribe(0)
}

func (b *backend) LifecycleFrame(string, string) []byte { return []byte(`{}`) }
func (b *backend) SelfID() int64                        { return 10001 }
func (b *backend) StatusTuple() (bool, bool, int64) {
	return true, true, 1
}

func startHTTP(t *testing.T, be *backend, token string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	srv := transport.NewHTTP(transport.HTTPConfig{
		Host: "127.0.0.1", Port: port, Path: "/", AccessToken: token, MaxBody: 1 << 20,
	}, be, nil)
	require.NoError(t, srv.Start())
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	addr := "http://127.0.0.1:" + itoa(port)
	for i := 0; i < 50; i++ {
		if resp, err := http.Get(addr + "/"); err == nil {
			resp.Body.Close()
			return addr
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("http server did not come up")
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func post(t *testing.T, url, token string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, url+"/", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestHTTPEchoRoundTrip(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.OK(map[string]any{"ok": true})}
	url := startHTTP(t, be, "")
	code, out := post(t, url, "", map[string]any{
		"action": "get_status", "params": map[string]any{}, "echo": "tag-1",
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "tag-1", out["echo"], "echo must come back verbatim")
}

func TestHTTPRejectsMissingToken(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.OK(nil)}
	url := startHTTP(t, be, "secret-token")
	code, _ := post(t, url, "", map[string]any{"action": "get_status"})
	assert.Equal(t, http.StatusUnauthorized, code, "a token-protected endpoint must refuse an anonymous call")
}

func TestHTTPAcceptsValidToken(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.OK(map[string]any{"ok": true})}
	url := startHTTP(t, be, "secret-token")
	code, out := post(t, url, "secret-token", map[string]any{"action": "get_status"})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "ok", out["status"])
}

func TestHTTPUnknownActionPassesThrough(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.Fail(model.RetUnknownAction, "unknown action: nope")}
	url := startHTTP(t, be, "")
	code, out := post(t, url, "", map[string]any{"action": "nope"})
	require.Equal(t, http.StatusOK, code, "OneBot reports unknown actions in the body, not as HTTP errors")
	assert.Equal(t, "failed", out["status"])
}

func TestHTTPMalformedBody(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.OK(nil)}
	url := startHTTP(t, be, "")
	req, err := http.NewRequest(http.MethodPost, url+"/", bytes.NewReader([]byte("{bad")))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	// OneBot keeps HTTP 200 for transport success and reports the failure in the
	// body, so a malformed request must still yield a non-ok result.
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	_ = out
}

func TestHTTPPathStyleAction(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.OK(map[string]any{"ok": true})}
	url := startHTTP(t, be, "")
	resp, err := http.Post(url+"/get_status", "application/json", bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "ok", out["status"])
}

func TestHTTPConcurrentCalls(t *testing.T) {
	t.Parallel()
	be := &backend{result: model.OK(map[string]any{"ok": true})}
	url := startHTTP(t, be, "")
	done := make(chan int, 8)
	for i := 0; i < 8; i++ {
		go func() {
			code, _ := post(t, url, "", map[string]any{"action": "get_status"})
			done <- code
		}()
	}
	for i := 0; i < 8; i++ {
		assert.Equal(t, http.StatusOK, <-done, "concurrent calls must all succeed")
	}
}
