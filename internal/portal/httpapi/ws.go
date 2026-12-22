package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/portal/auth"
	"obrt/internal/portal/store"
)

// Hub fans out persisted events to live WebSocket subscribers.
type Hub struct {
	mu   sync.RWMutex
	subs map[chan store.Event]struct{}
}

// NewHub creates an empty event hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[chan store.Event]struct{})}
}

func (h *Hub) subscribe() chan store.Event {
	ch := make(chan store.Event, 256)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) unsubscribe(ch chan store.Event) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// Publish delivers an event to all live subscribers without blocking.
func (h *Hub) Publish(ev store.Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

type wsFrame struct {
	Type    string          `json:"type"`
	Seq     int64           `json:"seq"`
	Data    json.RawMessage `json:"data"`
	LastSeq int64           `json:"lastSeq,omitempty"`
}

type wsClientMsg struct {
	typ     string
	lastSeq int64
}

func wsTokenFromRequest(r *http.Request) (token string, fromSubprotocol string) {
	if t := r.URL.Query().Get("token"); t != "" {
		return strings.TrimSpace(t), ""
	}
	proto := r.Header.Get("Sec-WebSocket-Protocol")
	for _, part := range strings.Split(proto, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "bf.") && len(part) > 3 {
			return part[3:], part
		}
	}
	return bearerToken(r), ""
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	token, fromProto := wsTokenFromRequest(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	u, err := s.Store.GetUserBySession(auth.HashToken(token), time.Now().Unix())
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid session")
		return
	}
	s.Store.TouchUser(u.UserID)

	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     sameOriginAllowed,
	}
	if fromProto != "" {
		upgrader.Subprotocols = []string{fromProto}
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	sub := s.Hub.subscribe()
	defer s.Hub.unsubscribe(sub)

	inbox := make(chan wsClientMsg, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn.SetReadLimit(1 << 20)
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		})
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			if mt == websocket.BinaryMessage {
				// Binary frames are reserved for future resource streaming; accept and ignore.
				continue
			}
			if mt != websocket.TextMessage {
				continue
			}
			var f wsFrame
			if err := json.Unmarshal(data, &f); err != nil {
				continue
			}
			msg := wsClientMsg{typ: f.Type, lastSeq: f.LastSeq}
			if f.LastSeq == 0 && f.Seq > 0 {
				msg.lastSeq = f.Seq
			}
			select {
			case inbox <- msg:
			case <-done:
				return
			}
		}
	}()

	writeJSONFrame := func(f wsFrame) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := conn.WriteJSON(f); err != nil {
			return false
		}
		return true
	}
	writeRawFrame := func(ev store.Event) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		payload := map[string]any{"type": ev.Type, "seq": ev.Seq, "data": ev.Data}
		if err := conn.WriteJSON(payload); err != nil {
			return false
		}
		return true
	}

	var lastSent int64

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return
		case msg := <-inbox:
			switch msg.typ {
			case "ping":
				if !writeJSONFrame(wsFrame{Type: "pong"}) {
					return
				}
			case "resume":
				events, err := s.Store.ListEventsAfter(msg.lastSeq, u.UserID, 2000)
				if err != nil {
					continue
				}
				for _, ev := range events {
					if !writeRawFrame(ev) {
						return
					}
					if ev.Seq > lastSent {
						lastSent = ev.Seq
					}
				}
			}
		case ev := <-sub:
			if ev.Seq <= lastSent {
				continue
			}
			if ev.AudienceUserID != "" && ev.AudienceUserID != u.UserID {
				continue
			}
			if !writeRawFrame(ev) {
				return
			}
			if ev.Seq > lastSent {
				lastSent = ev.Seq
			}
		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
