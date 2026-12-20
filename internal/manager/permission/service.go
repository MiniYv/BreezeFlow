package permission

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

// Service is the runtime guard: it owns the live store, endpoint policies,
// rate limit buckets, concurrency pools and the audit log.
type Service struct {
	log     *obs.Logger
	actions func() []model.PermissionActionInfo
	store   atomic.Pointer[Store]
	limiter *rateLimiter
	conc    *concurrencyManager
	audit   *auditLog
	now     func() time.Time
	wait    time.Duration

	mu        sync.Mutex
	instances map[string]model.ConcurrencyLimit
	policies  map[string]EndpointPolicy
}

// NewService builds a guard around the permissions file at opts.Path.
func NewService(opts Options) (*Service, error) {
	if opts.Wait <= 0 {
		opts.Wait = DefaultWait
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	st, err := Open(opts.Path, opts.Log)
	if err != nil {
		return nil, err
	}
	if opts.Actions != nil {
		st.SetActionCatalog(opts.Actions)
	}
	auditLog := opts.AuditLog
	if auditLog == nil {
		auditLog = opts.Log
	}
	s := &Service{
		log: opts.Log, actions: opts.Actions, limiter: newRateLimiter(),
		conc: newConcurrencyManager(), audit: newAuditLog(auditLog, opts.Now),
		now: opts.Now, wait: opts.Wait,
		instances: map[string]model.ConcurrencyLimit{},
		policies:  map[string]EndpointPolicy{},
	}
	s.store.Store(st)
	return s, nil
}

// SetPath reloads the store from a permissions file, keeping the old one on
// failure. The engine shares this service, so the new snapshot applies at once.
func (s *Service) SetPath(path string) error {
	st, err := Open(path, s.log)
	if err != nil {
		return err
	}
	if s.actions != nil {
		st.SetActionCatalog(s.actions)
	}
	s.store.Store(st)
	return nil
}

// Store returns the active permission store.
func (s *Service) Store() *Store { return s.store.Load() }

// Enabled reports whether a group allows an action, for tool list filtering.
func (s *Service) Enabled(groupID, action string) bool {
	st := s.store.Load()
	return st != nil && st.Enabled(groupID, action)
}

// Eval is an alias of Enabled for visibility checks.
func (s *Service) Eval(groupID, action string) bool { return s.Enabled(groupID, action) }

func (s *Service) policyKey(protocol, instanceID, endpointID string) string {
	return protocol + "|" + instanceID + "|" + endpointID
}

// SetEndpointPolicy registers the binding and overrides of one endpoint.
func (s *Service) SetEndpointPolicy(protocol, instanceID, endpointID string, pol EndpointPolicy) {
	if pol.RateLimit != nil {
		cp := *pol.RateLimit
		pol.RateLimit = &cp
	}
	if pol.Concurrency != nil {
		cp := *pol.Concurrency
		pol.Concurrency = &cp
	}
	s.mu.Lock()
	s.policies[s.policyKey(protocol, instanceID, endpointID)] = pol
	s.mu.Unlock()
}

// SetSharedEndpointPolicy registers an endpoint that serves every instance,
// such as the single MCP service: one registration, resolved for any instance.
func (s *Service) SetSharedEndpointPolicy(protocol, endpointID string, pol EndpointPolicy) {
	s.SetEndpointPolicy(protocol, "", endpointID, pol)
}

// RemoveEndpointPolicy forgets an endpoint binding.
func (s *Service) RemoveEndpointPolicy(protocol, instanceID, endpointID string) {
	s.mu.Lock()
	delete(s.policies, s.policyKey(protocol, instanceID, endpointID))
	s.mu.Unlock()
}

// policyFor resolves the binding and overrides of one endpoint. A shared
// endpoint such as the single MCP service is registered once without an
// instance id, while its principal still carries the live instance for
// concurrency accounting, so the lookup falls back to the shared key.
func (s *Service) policyFor(p model.Principal) (EndpointPolicy, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pol, ok := s.policies[s.policyKey(p.Protocol, p.InstanceID, p.EndpointID)]; ok {
		return pol, true
	}
	if p.InstanceID == "" {
		return EndpointPolicy{}, false
	}
	pol, ok := s.policies[s.policyKey(p.Protocol, "", p.EndpointID)]
	if !ok {
		return EndpointPolicy{}, false
	}
	return pol, true
}

// SetInstanceConcurrency sets the total external concurrency of one QQ instance.
func (s *Service) SetInstanceConcurrency(instanceID string, c model.ConcurrencyLimit) error {
	if err := ValidateInstanceConcurrency(c); err != nil {
		return err
	}
	if !c.Enabled {
		c = model.ConcurrencyLimit{Enabled: false}
	} else {
		c = sanitizeInstanceConcurrency(c)
	}
	s.mu.Lock()
	s.instances[instanceID] = c
	s.mu.Unlock()
	return nil
}

func (s *Service) instanceConcurrency(instanceID string) model.ConcurrencyLimit {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.instances[instanceID]
	if !ok {
		return model.ConcurrencyLimit{Enabled: true, Max: DefaultInstanceConcurrency}
	}
	return sanitizeInstanceConcurrency(c)
}

// RemoveInstance drops concurrency state and onebot endpoint policies of an
// instance that no longer exists.
func (s *Service) RemoveInstance(instanceID string) {
	s.mu.Lock()
	delete(s.instances, instanceID)
	prefix := "onebot|" + instanceID + "|"
	for key := range s.policies {
		if strings.HasPrefix(key, prefix) {
			delete(s.policies, key)
		}
	}
	s.mu.Unlock()
}

func (s *Service) effectivePolicy(g model.PermissionGroup, ap model.ActionPermission, pol EndpointPolicy, hasPol bool, instanceID string) (limit *model.RateLimit, endpointConc, instanceConc model.ConcurrencyLimit) {
	if ap.LimitEnabled {
		if ap.InheritLimit {
			if hasPol && pol.RateLimit != nil {
				if pol.RateLimit.Enabled {
					l := sanitizeLimit(model.RateLimit{Count: pol.RateLimit.Count, Window: pol.RateLimit.Window})
					limit = &l
				}
			} else if g.DefaultLimitEnabled {
				l := sanitizeLimit(g.DefaultLimit)
				limit = &l
			}
		} else {
			l := sanitizeLimit(ap.Limit)
			limit = &l
		}
	}
	conc := g.DefaultConcurrency
	if hasPol && pol.Concurrency != nil {
		conc = *pol.Concurrency
	}
	return limit, sanitizeEndpointConcurrency(conc), s.instanceConcurrency(instanceID)
}

func privileged(p model.Principal, has bool) bool {
	if !has {
		return true
	}
	return p.Internal || p.Protocol == "internal" || p.Protocol == "admin"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// Begin runs the full check chain: permission, concurrency wait, then rate
// limit. On success the returned lease must be finished after the handler.
func (s *Service) Begin(ctx context.Context, req Request) (*Lease, Decision) {
	st := s.store.Load()
	if st == nil {
		return nil, Decision{Outcome: OutcomeDenied, Retcode: RetPermissionDenied, Wording: WordingPermissionDenied}
	}
	p := req.Principal
	has := req.HasPrincipal
	if !has {
		p = model.Principal{Protocol: "admin", InstanceID: req.InstanceID, EndpointID: "panel"}
	}
	instanceID := firstNonEmpty(p.InstanceID, req.InstanceID)
	groupID := p.PermissionGroupID
	pol, hasPol := s.policyFor(p)
	if hasPol && pol.GroupID != "" {
		groupID = pol.GroupID
	}
	if groupID == "" {
		groupID = DefaultGroupID
	}
	info := auditInfo{
		protocol: p.Protocol, instanceID: instanceID, endpointID: p.EndpointID,
		groupID: groupID, action: req.Action, params: req.Params,
	}
	allow := func() (*Lease, Decision) {
		return &Lease{svc: s, info: info}, Decision{Allowed: true, Outcome: OutcomeAllowed, GroupID: groupID}
	}
	if privileged(p, has) || model.IsLockedAction(req.Action) {
		return allow()
	}
	snap := st.current()
	g, ok := snap.groups[groupID]
	if !ok {
		s.audit.record(info, OutcomeDenied, RetPermissionDenied)
		return nil, Decision{Outcome: OutcomeDenied, Retcode: RetPermissionDenied, Wording: WordingGroupNotFound, GroupID: groupID}
	}
	ap, ok := g.Actions[req.Action]
	if !ok || !ap.Enabled {
		s.audit.record(info, OutcomeDenied, RetPermissionDenied)
		return nil, Decision{Outcome: OutcomeDenied, Retcode: RetPermissionDenied,
			Wording: fmt.Sprintf("%s: %s", WordingPermissionDenied, req.Action), GroupID: groupID}
	}
	limit, endpointConc, instanceConc := s.effectivePolicy(g, ap, pol, hasPol, instanceID)

	waitCtx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	relEndpoint, ok := s.conc.acquire(waitCtx, "endpoint|"+s.policyKey(p.Protocol, instanceID, p.EndpointID), endpointConc, s.wait)
	if !ok {
		s.audit.record(info, OutcomeConcurrencyLimited, RetConcurrencyLimited)
		return nil, Decision{Outcome: OutcomeConcurrencyLimited, Retcode: RetConcurrencyLimited, Wording: WordingConcurrencyLimited, GroupID: groupID}
	}
	relInstance, ok := s.conc.acquire(waitCtx, "instance|"+instanceID, instanceConc, s.wait)
	if !ok {
		relEndpoint()
		s.audit.record(info, OutcomeConcurrencyLimited, RetConcurrencyLimited)
		return nil, Decision{Outcome: OutcomeConcurrencyLimited, Retcode: RetConcurrencyLimited, Wording: WordingConcurrencyLimited, GroupID: groupID}
	}
	if limit != nil {
		if !s.limiter.allow(instanceID+"|"+p.Protocol+"|"+p.EndpointID+"|"+req.Action, *limit, s.now()) {
			relInstance()
			relEndpoint()
			s.audit.record(info, OutcomeRateLimited, RetRateLimited)
			return nil, Decision{Outcome: OutcomeRateLimited, Retcode: RetRateLimited, Wording: WordingRateLimited, GroupID: groupID}
		}
	}
	return &Lease{svc: s, info: info, release: func() {
		relInstance()
		relEndpoint()
	}}, Decision{Allowed: true, Outcome: OutcomeAllowed, GroupID: groupID}
}

// AuditUnknown records an action name that did not resolve to a handler.
func (s *Service) AuditUnknown(ctx context.Context, instanceID, action string, params map[string]json.RawMessage) {
	p, has := model.PrincipalFrom(ctx)
	if !has {
		p = model.Principal{Protocol: "admin", InstanceID: instanceID, EndpointID: "panel"}
	}
	info := auditInfo{
		protocol: p.Protocol, instanceID: firstNonEmpty(p.InstanceID, instanceID),
		endpointID: p.EndpointID, groupID: p.PermissionGroupID, action: action, params: params,
	}
	if info.groupID == "" {
		info.groupID = DefaultGroupID
	}
	s.audit.record(info, OutcomeDenied, model.RetUnknownAction)
}

// Lease keeps the acquired concurrency slots until Finish.
type Lease struct {
	svc     *Service
	info    auditInfo
	release func()
	once    sync.Once
}

// Finish releases slots and writes the allowed audit record with the handler's
// retcode. Later calls are ignored.
func (l *Lease) Finish(retcode int) {
	if l == nil {
		return
	}
	l.once.Do(func() {
		if l.release != nil {
			l.release()
		}
		if l.svc != nil && l.svc.audit != nil {
			l.svc.audit.record(l.info, OutcomeAllowed, retcode)
		}
	})
}

// InternalContext marks a system-internal call that bypasses external
// permissions, rate limits and concurrency slots. It cannot be set by any
// external protocol adapter.
func InternalContext(ctx context.Context, instanceID string) context.Context {
	return model.WithPrincipal(ctx, model.Principal{
		Protocol: "internal", InstanceID: instanceID, EndpointID: "internal", Internal: true,
	})
}
