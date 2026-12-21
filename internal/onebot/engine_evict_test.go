package onebot

// engine_evict_test.go — a consumer that cannot keep up loses its channel, and
// the transport can only see "channel closed". These tests pin both the
// threshold and the log line that explains the disconnect afterwards.

import (
	"bytes"
	"strings"
	"testing"

	"obrt/internal/obs"
)

func newEvictEngine(log *obs.Logger) *Engine {
	return New(Config{InstanceID: "t", MessageFormat: "array"}, &fakeHost{healthy: true}, nil, log)
}

func TestSlowSubscriberIsEvictedAndLogged(t *testing.T) {
	var buf bytes.Buffer
	e := newEvictEngine(obs.New(obs.Warn, 16, &buf))

	ch, cancel := e.SubscribeFormat(1, "array")
	defer cancel()

	// One frame fills the buffer; every later one is a miss, and the engine
	// evicts on the ninth miss.
	for i := 0; i < maxSubscriberDrops+2; i++ {
		e.broadcast([]byte(`{"post_type":"message"}`), "array")
	}

	if got := e.Stats().Subscribers; got != 0 {
		t.Fatalf("subscriber survived eviction: %d left", got)
	}
	if _, ok := <-ch; !ok {
		t.Fatal("the buffered frame should still be readable")
	}
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed after eviction")
	}

	logged := buf.String()
	if !strings.Contains(logged, "evicted") {
		t.Fatalf("eviction was not logged: %q", logged)
	}
	if !strings.Contains(logged, "format=array") {
		t.Fatalf("log should name the format: %q", logged)
	}
}

func TestSubscriberSurvivesShortBurst(t *testing.T) {
	var buf bytes.Buffer
	e := newEvictEngine(obs.New(obs.Warn, 16, &buf))

	ch, cancel := e.SubscribeFormat(1, "array")
	defer cancel()

	// Filling the buffer plus maxSubscriberDrops misses is still allowed: the
	// threshold is "more than", so a short burst must not cost the consumer.
	for i := 0; i < maxSubscriberDrops+1; i++ {
		e.broadcast([]byte(`{"post_type":"message"}`), "array")
	}
	if got := e.Stats().Subscribers; got != 1 {
		t.Fatalf("subscriber dropped early: %d left", got)
	}
	if strings.Contains(buf.String(), "evicted") {
		t.Fatalf("nothing should be logged yet: %q", buf.String())
	}
	select {
	case <-ch:
	default:
		t.Fatal("the first frame should be buffered")
	}
}

func TestBroadcastAllLogsWithoutFormat(t *testing.T) {
	var buf bytes.Buffer
	e := newEvictEngine(obs.New(obs.Warn, 16, &buf))

	_, cancel := e.SubscribeFormat(1, "array")
	defer cancel()
	for i := 0; i < maxSubscriberDrops+2; i++ {
		e.broadcastAll([]byte(`{"post_type":"meta_event"}`))
	}
	logged := buf.String()
	if !strings.Contains(logged, "evicted") {
		t.Fatalf("broadcastAll eviction was not logged: %q", logged)
	}
	if strings.Contains(logged, "format=") {
		t.Fatalf("format-agnostic eviction should not name a format: %q", logged)
	}
}
