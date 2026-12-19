package uiapi

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"obrt/internal/netsec"
)

const (
	defaultSessionTTL = 12 * time.Hour
	defaultMaxSessions = 256
)

type sessionEntry struct {
	createdAt time.Time
	expiresAt time.Time
}

type sessionStore struct {
	mu          sync.Mutex
	token       string
	sessions    map[string]sessionEntry
	ttl         time.Duration
	maxSessions int
	nowFn       func() time.Time
}

func newSessionStore(token string) *sessionStore {
	return newSessionStoreWithOptions(token, defaultSessionTTL, defaultMaxSessions, time.Now)
}

func newSessionStoreWithOptions(token string, ttl time.Duration, maxSessions int, nowFn func() time.Time) *sessionStore {
	if token == "" {
		token = randomToken()
	}
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	if maxSessions <= 0 {
		maxSessions = defaultMaxSessions
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &sessionStore{
		token:       token,
		sessions:    make(map[string]sessionEntry),
		ttl:         ttl,
		maxSessions: maxSessions,
		nowFn:       nowFn,
	}
}

func (s *sessionStore) currentToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// rotateToken atomically replaces the panel secret and invalidates all existing
// sessions under s.mu, eliminating the race of swapping the store pointer.
func (s *sessionStore) rotateToken(token string) {
	if token == "" {
		token = randomToken()
	}
	s.mu.Lock()
	s.token = token
	s.sessions = make(map[string]sessionEntry)
	s.mu.Unlock()
}

func (s *sessionStore) login(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !netsec.ConstantTimeTokenEqual(token, s.token) {
		return "", false
	}

	now := s.nowFn()
	s.pruneExpiredLocked(now)
	for len(s.sessions) >= s.maxSessions {
		s.evictOldestLocked()
	}

	sess := randomToken()
	s.sessions[sess] = sessionEntry{
		createdAt: now,
		expiresAt: now.Add(s.ttl),
	}
	return sess, true
}

func (s *sessionStore) validate(r *http.Request) (string, bool) {
	candidates := extractSessionCandidates(r)
	if len(candidates) == 0 {
		return "", false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowFn()
	s.pruneExpiredLocked(now)

	var matched string
	for _, cand := range candidates {
		for sessKey := range s.sessions {
			if netsec.ConstantTimeTokenEqual(cand, sessKey) {
				matched = sessKey
			}
		}
		if matched != "" {
			return matched, true
		}
	}
	return "", false
}

func (s *sessionStore) logout(r *http.Request) {
	// Accept the same credentials validate() accepts: cookie or Authorization Bearer.
	candidates := extractSessionCandidates(r)
	if len(candidates) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cand := range candidates {
		for sessKey := range s.sessions {
			if netsec.ConstantTimeTokenEqual(cand, sessKey) {
				delete(s.sessions, sessKey)
			}
		}
	}
}

func (s *sessionStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func (s *sessionStore) pruneExpiredLocked(now time.Time) {
	for k, ent := range s.sessions {
		if now.After(ent.expiresAt) {
			delete(s.sessions, k)
		}
	}
}

func (s *sessionStore) evictOldestLocked() {
	var oldestKey string
	var oldestEntry sessionEntry
	first := true
	for k, ent := range s.sessions {
		if first ||
			ent.createdAt.Before(oldestEntry.createdAt) ||
			(ent.createdAt.Equal(oldestEntry.createdAt) && ent.expiresAt.Before(oldestEntry.expiresAt)) ||
			(ent.createdAt.Equal(oldestEntry.createdAt) && ent.expiresAt.Equal(oldestEntry.expiresAt) && k < oldestKey) {
			oldestKey = k
			oldestEntry = ent
			first = false
		}
	}
	if !first {
		delete(s.sessions, oldestKey)
	}
}

func extractSessionCandidates(r *http.Request) []string {
	var candidates []string
	if c, err := r.Cookie("obrt_session"); err == nil && c.Value != "" {
		candidates = append(candidates, c.Value)
	}
	if tok, ok := extractBearerToken(r.Header.Get("Authorization")); ok {
		candidates = append(candidates, tok)
	}
	return candidates
}

// extractBearerToken parses an RFC 6750 Bearer Authorization header.
// Non-Bearer schemes (e.g. Basic) or malformed headers are rejected.
func extractBearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	if len(header) <= len("Bearer ") {
		return "", false
	}
	if !strings.EqualFold(header[:6], "Bearer") || (header[6] != ' ' && header[6] != '\t') {
		return "", false
	}
	tok := strings.TrimSpace(header[7:])
	if tok == "" {
		return "", false
	}
	return tok, true
}
