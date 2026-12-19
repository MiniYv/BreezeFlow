package onebot

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/model"
)

type blockingSendHost struct {
	fakeHost
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (b *blockingSendHost) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	select {
	case b.started <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return model.SendResult{MessageID: 1, Seq: 1}, nil
	case <-ctx.Done():
		return model.SendResult{}, ctx.Err()
	}
}

func TestExecuteAsyncDetachedContextAndBackpressure(t *testing.T) {
	host := &blockingSendHost{
		fakeHost: fakeHost{healthy: true},
		started:  make(chan struct{}, maxAsyncConcurrency+4),
		release:  make(chan struct{}),
	}
	e := New(Config{
		InstanceID:     "async-test",
		MessageFormat:  "array",
		CommandTimeout: 2 * time.Second,
	}, host, nil, nil)
	e.SetLogin(10001, "tester")
	e.SetOnline(true)

	reqParams := map[string]json.RawMessage{
		"group_id": json.RawMessage(`20001`),
		"message":  json.RawMessage(`"hi"`),
	}

	// Fill all maxAsyncConcurrency slots; every accepted call must return
	// status="async", retcode=1 immediately with echo intact.
	for i := 0; i < maxAsyncConcurrency; i++ {
		callCtx, cancel := context.WithCancel(context.Background())
		res := e.Execute(callCtx, model.ActionRequest{
			Action: "send_group_msg_async",
			Params: reqParams,
			Echo:   json.RawMessage(`"ok-slot"`),
		})
		cancel() // simulate HTTP request finishing right after async ack
		if res.Status != "async" || res.Retcode != model.RetAsync || res.Failed() {
			t.Fatalf("slot %d: want async/1, got %+v", i, res)
		}
		if string(res.Echo) != `"ok-slot"` {
			t.Fatalf("slot %d echo lost: %s", i, res.Echo)
		}
	}

	// Once all slots are occupied, additional _async requests must be rejected
	// immediately with RetFailed instead of spawning unbounded goroutines.
	rejected := e.Execute(context.Background(), model.ActionRequest{
		Action: "send_group_msg_async",
		Params: reqParams,
		Echo:   json.RawMessage(`"overflow"`),
	})
	if rejected.Retcode != model.RetFailed || !rejected.Failed() {
		t.Fatalf("overflow must fail with RetFailed, got %+v", rejected)
	}
	if string(rejected.Echo) != `"overflow"` {
		t.Fatalf("overflow echo lost: %s", rejected.Echo)
	}

	// Wait until all in-flight slots actually entered Send (proving canceled
	// caller contexts did not cancel the detached async execution).
	for i := 0; i < maxAsyncConcurrency; i++ {
		select {
		case <-host.started:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d/%d async workers entered host.Send", i, maxAsyncConcurrency)
		}
	}

	// Release workers and verify slots become available again.
	close(host.release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		res := e.Execute(context.Background(), model.ActionRequest{
			Action: "get_status_async",
			Echo:   json.RawMessage(`"recovered"`),
		})
		if res.Status == "async" && res.Retcode == model.RetAsync {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("async pool never recovered after workers finished: %+v", res)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestExecuteJSONPreservesEchoOnErrors(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})

	missingAction := e.ExecuteJSON(context.Background(), []byte(`{"params":{},"echo":"e-missing"}`))
	if missingAction.Retcode != model.RetBadRequest || string(missingAction.Echo) != `"e-missing"` {
		t.Fatalf("missing action must preserve echo: %+v", missingAction)
	}

	badParams := e.ExecuteJSON(context.Background(), []byte(`{"action":"get_status","params":"bad","echo":"e-bad"}`))
	if badParams.Retcode != model.RetBadRequest || string(badParams.Echo) != `"e-bad"` {
		t.Fatalf("invalid params json must preserve echo: %+v", badParams)
	}
}

func TestHasActionRecognisesAsyncAndRateLimitedSuffixes(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	if !e.HasAction("send_group_msg_async") {
		t.Fatal("HasAction must recognise _async suffix")
	}
	if !e.HasAction("send_group_msg_rate_limited") {
		t.Fatal("HasAction must recognise _rate_limited suffix")
	}
	if e.HasAction("nonexistent_async") {
		t.Fatal("HasAction must reject unknown base with _async")
	}
}

func TestEngineOptionalProvidersWireCleanly(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)

	var credDomain atomic.Value
	e.SetCredentialProvider(func(_ context.Context, domain string) (CookieData, error) {
		credDomain.Store(domain)
		return CookieData{UIN: 10001, SKey: "@sk", PSKey: "psk"}, nil
	})
	res := e.Execute(context.Background(), model.ActionRequest{
		Action: "get_credentials",
		Params: map[string]json.RawMessage{"domain": json.RawMessage(`"qun.qq.com"`)},
	})
	if res.Failed() || credDomain.Load() != "qun.qq.com" {
		t.Fatalf("get_credentials via SetCredentialProvider failed: res=%+v domain=%v", res, credDomain.Load())
	}
}
