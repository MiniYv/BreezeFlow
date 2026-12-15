package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"obrt/internal/obs"
)

type Stub struct {
	mu        sync.RWMutex
	order     []string
	instances map[string]*stubInstance
	logs      map[string][]LogEntry
	subs      map[string]map[int64]stubSub
	nextSub   int64
	version   string
	started   time.Time
	level     string
}

type stubSub struct {
	ch  chan LogEntry
	min obs.Level
}

type stubInstance struct {
	view InstanceView
}

func NewStub(version string) *Stub {
	return &Stub{
		instances: map[string]*stubInstance{},
		logs:      map[string][]LogEntry{},
		subs:      map[string]map[int64]stubSub{},
		version:   version,
		started:   time.Now(),
		level:     "info",
	}
}

func (s *Stub) AddInstance(id string, uin int64, nickname string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.instances[id]; !ok {
		s.order = append(s.order, id)
	}
	s.instances[id] = &stubInstance{view: InstanceView{
		ID: id, Enabled: true, UIN: uin, Nickname: nickname, Online: true, Good: true,
		UptimeSec: 42, Source: "fake", HTTPPort: 3000, WSPort: 3001,
		Adapters: []AdapterView{
			{Kind: "http", Name: "onebot-http", Status: "ok", Detail: "listening 127.0.0.1:3000"},
			{Kind: "ws", Name: "onebot-ws", Status: "ok", Detail: "listening 127.0.0.1:3001"},
		},
	}}
}

func (s *Stub) AppendLog(instanceID, level, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := LogEntry{ID: int64(len(s.logs[instanceID]) + 1), Time: time.Now().UnixMilli(),
		Level: level, Scope: "stub", Msg: msg}
	s.logs[instanceID] = append(s.logs[instanceID], e)
	el, _ := obs.ParseLevel(e.Level)
	for _, sub := range s.subs[instanceID] {
		if el < sub.min {
			continue
		}
		select {
		case sub.ch <- e:
		default:
		}
	}
}

func (s *Stub) State() StateView {
	return StateView{Version: s.version, UptimeSec: s.UptimeSec(), Instances: s.Instances(), LogLevel: s.level}
}

func (s *Stub) Instances() []InstanceView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]InstanceView, 0, len(s.order))
	for _, id := range s.order {
		if inst, ok := s.instances[id]; ok {
			out = append(out, inst.view)
		}
	}
	return out
}

func (s *Stub) CreateInstance(spec InstanceSpec) error {
	if spec.ID == "" {
		return fmt.Errorf("id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.instances[spec.ID]; exists {
		return fmt.Errorf("instance %q already exists", spec.ID)
	}
	s.order = append(s.order, spec.ID)
	s.instances[spec.ID] = &stubInstance{view: InstanceView{
		ID: spec.ID, Enabled: spec.Enabled, UIN: spec.UIN, Source: spec.Source,
		HTTPPort: spec.HTTPPort, WSPort: spec.WSPort,
		Adapters: []AdapterView{{Kind: "http", Name: "onebot-http", Status: "disabled"}},
	}}
	return nil
}

func (s *Stub) UpdateInstance(id string, patch InstancePatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst, ok := s.instances[id]
	if !ok {
		return fmt.Errorf("instance %q not found", id)
	}
	if patch.Enabled != nil {
		inst.view.Enabled = *patch.Enabled
		inst.view.Online = *patch.Enabled
	}
	if patch.Source != nil {
		inst.view.Source = *patch.Source
	}
	if patch.HTTPPort != nil {
		inst.view.HTTPPort = *patch.HTTPPort
	}
	if patch.WSPort != nil {
		inst.view.WSPort = *patch.WSPort
	}
	return nil
}

func (s *Stub) DeleteInstance(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.instances[id]; !ok {
		return fmt.Errorf("instance %q not found", id)
	}
	delete(s.instances, id)
	out := s.order[:0]
	for _, cur := range s.order {
		if cur != id {
			out = append(out, cur)
		}
	}
	s.order = out
	return nil
}

func (s *Stub) RestartInstance(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst, ok := s.instances[id]
	if !ok {
		return fmt.Errorf("instance %q not found", id)
	}
	inst.view.Online = inst.view.Enabled
	return nil
}

func (s *Stub) Logs(instanceID, level string, after int64, limit int) ([]LogEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.instances[instanceID]; !ok {
		return nil, fmt.Errorf("instance %q not found", instanceID)
	}
	var out []LogEntry
	for _, e := range s.logs[instanceID] {
		if e.ID <= after {
			continue
		}
		if level != "" && e.Level != level {
			continue
		}
		out = append(out, e)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Stub) SubscribeLogs(instanceID, level string) (<-chan LogEntry, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.instances[instanceID]; !ok {
		return nil, nil, fmt.Errorf("instance %q not found", instanceID)
	}
	min, ok := obs.ParseLevel(level)
	if !ok {
		min = obs.Debug
	}
	ch := make(chan LogEntry, 64)
	id := s.nextSub
	s.nextSub++
	if s.subs[instanceID] == nil {
		s.subs[instanceID] = map[int64]stubSub{}
	}
	s.subs[instanceID][id] = stubSub{ch: ch, min: min}
	return ch, func() {
		s.mu.Lock()
		if subs, ok := s.subs[instanceID]; ok {
			if cur, ok2 := subs[id]; ok2 {
				delete(subs, id)
				close(cur.ch)
			}
		}
		s.mu.Unlock()
	}, nil
}

func (s *Stub) Action(instanceID string, raw []byte) (map[string]any, error) {
	s.mu.RLock()
	_, ok := s.instances[instanceID]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("instance %q not found", instanceID)
	}
	var req struct {
		Action string `json:"action"`
		Echo   any    `json:"echo"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	if req.Action == "" {
		return nil, fmt.Errorf("action is required")
	}
	return map[string]any{
		"status":  "ok",
		"retcode": 0,
		"data":    map[string]any{"action": req.Action, "instance": instanceID},
	}, nil
}

func (s *Stub) ActionNames(instanceID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.instances[instanceID]; !ok {
		return nil, fmt.Errorf("instance %q not found", instanceID)
	}
	return []string{"get_login_info", "get_status", "get_version_info", "send_msg"}, nil
}

func (s *Stub) ActionDocs(instanceID string) ([]ActionDoc, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.instances[instanceID]; !ok {
		return nil, fmt.Errorf("instance %q not found", instanceID)
	}
	// Mirror the real registry shape so the panel's action debugger can be
	// exercised without a live QQ session.
	return []ActionDoc{
		{Name: "get_login_info", Category: "info", Summary: "login info", Type: "onebot"},
		{Name: "send_group_msg", Category: "message", Summary: "send group message", Type: "onebot",
			Params: []ActionParam{{Name: "group_id", Type: "integer", Required: true}}},
		{Name: "inject_message", Category: "debug", Summary: "inject an event", Type: "bf",
			Params: []ActionParam{{Name: "user_id", Type: "integer", Required: true}}},
	}, nil
}

func (s *Stub) Version() string { return s.version }

func (s *Stub) UptimeSec() int64 { return int64(time.Since(s.started).Seconds()) }

func (s *Stub) SetLogLevel(level string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.level = level
	return nil
}

func (s *Stub) Servers(instanceID string) ([]ServerView, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return nil, nil
}

func (s *Stub) CreateServer(instanceID string, spec ServerSpec) error { return nil }

func (s *Stub) UpdateServer(instanceID, serverID string, spec ServerSpec) error {
	return nil
}

func (s *Stub) DeleteServer(instanceID, serverID string) error { return nil }

func (s *Stub) Scan() (QQScan, error) { return QQScan{}, nil }

func (s *Stub) Inject(req InjectRequest) (InjectResult, error) {
	return InjectResult{}, nil
}

func (s *Stub) Detach() error { return nil }
