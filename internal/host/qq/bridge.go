// The Go side of the bridge: install it once, then drive it over loopback HTTP.
//
// Everything decision-shaped lives here. The JS file only maps a name to one
// atomic call, so a wrong call order, a retry or a fallback is a Go bug in a
// place that can be tested, not a string that only fails at runtime inside QQ.
package qq

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed bridge.js
var bridgeJS string

// BridgeVersion is embedded into bridge.js at install time; the runtime compares
// it against the live bridge so a rebuilt binary refreshes the script without
// touching QQ any other way.
const BridgeVersion = 183

// bridgeToken gates the loopback call server. It is set once before install and
// read afterwards, so no locking is needed.
var bridgeToken string

// SetBridgeToken sets the shared secret guarding the loopback call server.
func SetBridgeToken(t string) { bridgeToken = t }

// BridgePort is where the JS side listens for calls. Kept fixed: the live
// bridge inside QQ persists across obrtd restarts, so a changing port would
// desync until QQ itself restarts.
const BridgePort = 30011

// EventPort receives pushed events. Kept fixed for the same reason: the bridge
// script installed inside QQ still posts to the port it was built with.
const EventPort = 30012

// listenerNames covers the callbacks this build of QQ dispatches. A name QQ
// never calls costs nothing; a missing one loses the event.
// onMsgInfoListUpdate/onMsgInfoListAdd stay registered: a recall's gray tip can
// arrive through them, so dropping them made recalls intermittent.
var listenerNames = []string{
	"onRecvMsg", "onRecvSysMsg", "onMsgInfoListUpdate", "onMsgInfoListAdd",
	"onAddSendMsg", "onMsgRecall", "onMsgDelete", "onMsgBoxChanged",
	"onMsgAbstractUpdate", "onKickedOffLine", "onRecvOnlineFileMsg",
	"onRichMediaDownloadComplete", "onGroupFileInfoUpdate",
	"onContactUnreadCntUpdate", "onInputStatusPush", "onUserOnlineStatusChanged",
	"onLineDev",
}

// bridgeAddr returns the loopback call URL. An env override lets a test point
// the service at a fake bridge instead of the live one on the fixed port.
func bridgeAddr() string {
	if p := os.Getenv("BREEZEFLOW_BRIDGE_PORT"); p != "" {
		return "http://127.0.0.1:" + p + "/call"
	}
	return fmt.Sprintf("http://127.0.0.1:%d/call", BridgePort)
}

// Call is one atomic QQ API call, executed inside QQ and answered in the same
// exchange. The value comes back as JSON text.
type Call struct {
	name string
	args []any
	svc  *Service
}

// Call starts an atomic call. args are JSON-serialisable; the JS side spreads
// them positionally.
func (s *Service) Call(name string, args ...any) *Call {
	return &Call{name: name, args: args, svc: s}
}

// Do performs the call and decodes its result into out, when out is non-nil.
func (c *Call) Do(ctx context.Context, out any) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		err := c.do(ctx, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isNotReady(err) {
			return err
		}
	}
	return lastErr
}

// isNotReady reports whether a failure looks like QQ's services still starting.
func isNotReady(err error) bool {
	s := err.Error()
	return strings.Contains(s, "Cannot convert undefined or null") ||
		strings.Contains(s, "msg service is nullptr")
}

// do routes one atomic call: goq IPC first, the loopback HTTP bridge as the
// fallback while the goq pipe is not connected yet.
func (c *Call) do(ctx context.Context, out any) error {
	if c.svc != nil && c.svc.goq != nil {
		if err := c.doGoq(ctx, out); err == nil || !errors.Is(err, errGoqUnavailable) {
			return err
		}
		// goq is switched on but nothing has connected yet; keep serving over
		// HTTP until it does.
	}
	return c.doHTTP(ctx, out)
}

// doGoq runs one atomic call over the goq IPC channel. The ack body carries the
// result as raw JSON (single-encoded), unlike the HTTP bridge's double-encoded
// string, so it is decoded straight into out.
func (c *Call) doGoq(ctx context.Context, out any) error {
	data, err := c.svc.goq.Call(ctx, c.name, c.args)
	if err != nil {
		return err
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (c *Call) doHTTP(ctx context.Context, out any) error {
	body, err := json.Marshal(map[string]any{"name": c.name, "args": c.args})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridgeAddr(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	if bridgeToken != "" {
		req.Header.Set("x-bf-token", bridgeToken)
	}
	resp, err := c.svc.http.Do(req)
	if err != nil {
		c.svc.markBridgeDown()
		return fmt.Errorf("%s: %w", c.name, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	var ack struct {
		OK   bool            `json:"ok"`
		JSON json.RawMessage `json:"json"`
		Err  string          `json:"err"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		return fmt.Errorf("%s: bad reply: %w", c.name, err)
	}
	if !ack.OK {
		return fmt.Errorf("%s: %s", c.name, ack.Err)
	}
	if out != nil && len(ack.JSON) > 0 {
		// The bridge sends the value as a JSON *string*, so it is decoded twice.
		var text string
		if err := json.Unmarshal(ack.JSON, &text); err == nil {
			if strings.TrimSpace(text) == "" || text == "null" {
				return nil
			}
			return json.Unmarshal([]byte(text), out)
		}
		return json.Unmarshal(ack.JSON, out)
	}
	return nil
}

// BridgeResponding reports whether bridge.js is running in QQ at all.
//
// Distinguishing this from "listener registered" is what keeps the installer from
// being queued over and over: a bridge that answers needs no reinstall, only time
// for the client to build its message service.
func (s *Service) BridgeResponding(ctx context.Context) bool {
	var st map[string]any
	return s.Call("status").Do(ctx, &st) == nil
}

// ProbeStatus returns the raw status map, so a failed install can quote what the
// bridge actually reported (addRet, lastError) instead of "not ready".
func (s *Service) ProbeStatus(ctx context.Context) (map[string]any, error) {
	var st map[string]any
	err := s.Call("status").Do(ctx, &st)
	return st, err
}

// BridgeVersion returns the version the live bridge reports, or -1 when it is
// unreachable or predates versioning.
func (s *Service) BridgeVersion(ctx context.Context) int {
	var st struct {
		BridgeVer int `json:"bridgeVer"`
	}
	if err := s.Call("status").Do(ctx, &st); err != nil || st.BridgeVer == 0 {
		return -1
	}
	return st.BridgeVer
}

// BridgeAlive reports whether a bridge is serving AND its listener registered.
//
// A bridge that answers but whose listener registration failed is the state early
// injection produces: the client had not built its message service yet. Probing
// for both facts lets the runtime retry the install instead of staying silent.
func (s *Service) BridgeAlive(ctx context.Context) bool {
	// The bridge reports addRet as a string, so an int field would fail to decode
	// and this probe would answer false forever. Accept either shape.
	var st struct {
		AddRet any `json:"addRet"`
	}
	if err := s.Call("status").Do(ctx, &st); err != nil {
		return false
	}
	switch v := st.AddRet.(type) {
	case float64:
		return int(v) != -1
	case string:
		return v != "" && v != "-1"
	}
	return false
}

// LoginPageDone reports whether the bridge sees a logged-in client, which is the
// signal to retire the login page on a platform whose hello carries no account.
func (s *Service) LoginPageDone(ctx context.Context) bool {
	var st struct {
		HasSession bool `json:"hasSession"`
		HasMsgs    bool `json:"hasMsgs"`
	}
	if err := s.Call("status").Do(ctx, &st); err != nil {
		return false
	}
	return st.HasSession && st.HasMsgs
}

// InstallBridge loads bridge.js into QQ's context.
//
// It rides the connection the service already owns. A fresh pipe connection is
// not an option: the pipe serves a single client and the event reader holds it.
// The script goes in unwrapped because the async wrapper never writes its result
// file on this client, which made every wrapped install look like a timeout
// while the same script sent raw arrived on the first attempt. The ack only
// promises "queued" -- the run happens on QQs next napi call, so the probe, not
// this call, decides whether the bridge came up.
func (s *Service) InstallBridge() error {
	if err := EnsurePaths(); err != nil {
		return err
	}
	return s.rpc.SendRaw(BridgeSource())
}

// The script is wrapped in a try/catch on purpose: a snippet that throws leaves
// a pending exception in the napi env and every later run_script fails until QQ
// restarts. Early in the client's life the bridge has no message service yet so
// it does throw; swallowing that keeps the channel reusable.
func BridgeSource() string {
	src := bridgeJS
	src = strings.ReplaceAll(src, "{{bridgePort}}", fmt.Sprintf("%d", BridgePort))
	src = strings.ReplaceAll(src, "{{eventPort}}", fmt.Sprintf("%d", EventPort))
	src = strings.ReplaceAll(src, "{{bridgeVer}}", strconv.Itoa(BridgeVersion))
	src = strings.ReplaceAll(src, "{{bridgeToken}}", bridgeToken)
	src = strings.ReplaceAll(src, "{{inboxPath}}", strings.ReplaceAll(InboxPath, `\`, `\\`))
	names := make([]string, 0, len(listenerNames))
	for _, n := range listenerNames {
		names = append(names, `"`+n+`"`)
	}
	src = strings.ReplaceAll(src, "{{listenerNames}}", "["+strings.Join(names, ",")+"]")
	return "try {\n" + src + "\n} catch (bfErr) { globalThis.__bfLastError = String(bfErr); }"
}

func (s *Service) markBridgeDown() {
	s.mu.Lock()
	s.bridgeOK = false
	s.mu.Unlock()
}

// BridgeReady reports whether the last call reached the JS side.
func (s *Service) BridgeReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bridgeOK
}

// eventServer receives pushed events and hands them to the caller.
//
// A worker per connection is fine: the JS side pushes one event per request and
// closes, and the runtime is single-instance.
type eventServer struct {
	srv  *http.Server
	mu   sync.Mutex
	seen int64
}

// startEventServer begins accepting events on EventPort.
func StartEventServer(handle func(line []byte)) (*eventServer, error) {
	mux := http.NewServeMux()
	es := &eventServer{}
	mux.HandleFunc("/event", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		if len(body) > 0 {
			handle(body)
		}
	})
	es.srv = &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", EventPort),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	ln, err := net.Listen("tcp", es.srv.Addr)
	if err != nil {
		return nil, err
	}
	go func() { _ = es.srv.Serve(ln) }()
	return es, nil
}

func (e *eventServer) Close() { _ = e.srv.Close() }
