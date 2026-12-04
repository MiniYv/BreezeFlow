package uiapi

import (
	"net/http"
	"sync"
	"time"
)

type sessionStore struct {
	mu       sync.Mutex
	token    string
	sessions map[string]time.Time
	ttl      time.Duration
}

func newSessionStore(token string) *sessionStore {
	if token == "" {
		token = randomToken()
	}
	return &sessionStore{token: token, sessions: map[string]time.Time{}, ttl: 12 * time.Hour}
}

func (s *sessionStore) login(token string) (string, bool) {
	if token == "" || token != s.token {
		return "", false
	}
	sess := randomToken()
	s.mu.Lock()
	s.sessions[sess] = time.Now().Add(s.ttl)
	s.mu.Unlock()
	return sess, true
}

func (s *sessionStore) validate(r *http.Request) (string, bool) {
	candidates := []string{}
	if c, err := r.Cookie("obrt_session"); err == nil && c.Value != "" {
		candidates = append(candidates, c.Value)
	}
	if v := r.Header.Get("Authorization"); len(v) > 7 {
		candidates = append(candidates, v[7:])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range candidates {
		exp, ok := s.sessions[c]
		if !ok {
			continue
		}
		if time.Now().After(exp) {
			delete(s.sessions, c)
			continue
		}
		return c, true
	}
	return "", false
}

func (s *sessionStore) logout(r *http.Request) {
	// Accept the same credentials validate() accepts: the panel normally sends a
	// cookie, but API clients use the Authorization header. Reading only the
	// cookie left a header-authenticated session alive after "logout".
	var candidates []string
	if c, err := r.Cookie("obrt_session"); err == nil && c.Value != "" {
		candidates = append(candidates, c.Value)
	}
	if v := r.Header.Get("Authorization"); len(v) > 7 {
		candidates = append(candidates, v[7:])
	}
	s.mu.Lock()
	for _, c := range candidates {
		delete(s.sessions, c)
	}
	s.mu.Unlock()
}
