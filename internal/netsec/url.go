package netsec

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultDownloadTimeout is the default end-to-end deadline for safe HTTP downloads.
	DefaultDownloadTimeout = 60 * time.Second
	// MaxDownloadTimeout is the upper bound for safe HTTP client timeouts.
	MaxDownloadTimeout = 300 * time.Second
	// DefaultWebhookTimeout is the default timeout for webhook delivery.
	DefaultWebhookTimeout = 5 * time.Second
	// DefaultMaxRedirects is the default maximum redirect hops followed.
	DefaultMaxRedirects = 5
	// MaxAllowedRedirects is the hard ceiling for redirect hops.
	MaxAllowedRedirects = 10
)

// URLPolicy configures SSRF and destination controls for remote HTTP requests.
type URLPolicy struct {
	AllowPrivate     bool
	AllowedHostnames []string
	AllowedSchemes   []string // default: http, https
}

type lookupIPAddrFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// ValidateRemoteURL parses and validates rawURL against policy. It rejects
// control characters, disallowed schemes, embedded userinfo, empty/malformed
// hosts, restricted internal hostnames, private/obfuscated IP literals (unless
// policy.AllowPrivate is set), and hosts outside policy.AllowedHostnames.
func ValidateRemoteURL(rawURL string, policy URLPolicy) (*url.URL, error) {
	if strings.ContainsAny(rawURL, "\r\n\x00") {
		return nil, errors.New("netsec: URL contains forbidden control characters")
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("netsec: empty URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("netsec: invalid URL: %w", err)
	}

	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if !schemeAllowed(scheme, policy.AllowedSchemes) {
		return nil, fmt.Errorf("netsec: scheme %q is not allowed", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("netsec: embedded credentials in URL are not allowed")
	}

	host := normalizeHost(u.Hostname())
	if host == "" {
		return nil, errors.New("netsec: URL missing hostname")
	}
	if p := u.Port(); p != "" {
		portNum, perr := strconv.Atoi(p)
		if perr != nil || portNum < 1 || portNum > 65535 {
			return nil, fmt.Errorf("netsec: invalid port %q", p)
		}
	}

	if err := validateHostAgainstPolicy(host, policy); err != nil {
		return nil, err
	}
	return u, nil
}

func schemeAllowed(scheme string, allowed []string) bool {
	if scheme == "" {
		return false
	}
	if len(allowed) == 0 {
		return scheme == "http" || scheme == "https"
	}
	for _, s := range allowed {
		if strings.ToLower(strings.TrimSpace(s)) == scheme {
			return true
		}
	}
	return false
}

func normalizeHost(host string) string {
	h := strings.TrimSpace(host)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

func isRestrictedHostname(host string) bool {
	switch host {
	case "localhost", "metadata", "metadata.google.internal", "instance-data":
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func matchesAllowedHostnames(host string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, raw := range allowed {
		pat := normalizeHost(raw)
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".example.com"
			if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
				return true
			}
			continue
		}
		if host == pat {
			return true
		}
	}
	return false
}

func validateHostAgainstPolicy(host string, policy URLPolicy) error {
	if !matchesAllowedHostnames(host, policy.AllowedHostnames) {
		return fmt.Errorf("netsec: host %q is not in allowed hostnames", host)
	}
	if !policy.AllowPrivate {
		if isRestrictedHostname(host) {
			return fmt.Errorf("netsec: restricted hostname %q is blocked", host)
		}
		if looksLikeIPLiteral(host) && IsPrivateOrReservedIP(host) {
			return fmt.Errorf("netsec: private or reserved IP %q is blocked", host)
		}
	}
	return nil
}

// NewSafeTransport constructs an *http.Transport with DNS-pinning dial checks:
// it resolves all IPs for the target host once, rejects the request if any IP
// is private/reserved/invalid (unless policy.AllowPrivate is true), dials the
// pre-validated IP directly while preserving TLS SNI for the original hostname,
// and re-verifies conn.RemoteAddr() after connection establishment.
func NewSafeTransport(policy URLPolicy) *http.Transport {
	return newSafeTransportWithLookup(policy, net.DefaultResolver.LookupIPAddr)
}

func newSafeTransportWithLookup(policy URLPolicy, lookup lookupIPAddrFunc) *http.Transport {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	baseDialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("netsec: invalid dial address %q: %w", addr, err)
		}
		normHost := normalizeHost(host)
		if normHost == "" {
			return nil, errors.New("netsec: empty dial host")
		}
		if err := validateHostAgainstPolicy(normHost, policy); err != nil {
			return nil, err
		}

		pinned, err := resolveAndPinIPs(ctx, normHost, policy, lookup)
		if err != nil {
			return nil, err
		}

		var lastErr error
		for _, ip := range pinned {
			target := net.JoinHostPort(ip.String(), port)
			conn, derr := baseDialer.DialContext(ctx, network, target)
			if derr != nil {
				lastErr = derr
				continue
			}
			if !policy.AllowPrivate {
				if err := verifyRemoteConnAddr(conn); err != nil {
					_ = conn.Close()
					return nil, err
				}
			}
			return conn, nil
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("netsec: no reachable IP for %q", normHost)
		}
		return nil, lastErr
	}
	return tr
}

func resolveAndPinIPs(ctx context.Context, normHost string, policy URLPolicy, lookup lookupIPAddrFunc) ([]netip.Addr, error) {
	if looksLikeIPLiteral(normHost) {
		if !policy.AllowPrivate && IsPrivateOrReservedIP(normHost) {
			return nil, fmt.Errorf("netsec: IP literal %q is private or reserved", normHost)
		}
		cleaned := normHost
		if strings.ContainsRune(cleaned, ':') {
			if idx := strings.IndexByte(cleaned, '%'); idx >= 0 {
				cleaned = cleaned[:idx]
			}
		}
		parsed, err := netip.ParseAddr(cleaned)
		if err != nil || !parsed.IsValid() {
			return nil, fmt.Errorf("netsec: invalid IP literal %q", normHost)
		}
		if !policy.AllowPrivate && IsPrivateOrReservedAddr(parsed) {
			return nil, fmt.Errorf("netsec: IP %s is private or reserved", parsed)
		}
		if parsed.Is4In6() {
			parsed = parsed.Unmap()
		}
		return []netip.Addr{parsed}, nil
	}

	ips, err := lookup(ctx, normHost)
	if err != nil {
		return nil, fmt.Errorf("netsec: DNS lookup failed for %q: %w", normHost, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("netsec: DNS lookup returned no addresses for %q", normHost)
	}

	pinned := make([]netip.Addr, 0, len(ips))
	for _, ipAddr := range ips {
		a, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok || !a.IsValid() {
			return nil, fmt.Errorf("netsec: DNS lookup returned invalid IP %q for %q", ipAddr.IP.String(), normHost)
		}
		// Check BEFORE unmapping as well as unmapped form; any single private/reserved IP rejects the entire lookup.
		if !policy.AllowPrivate && IsPrivateOrReservedAddr(a) {
			return nil, fmt.Errorf("netsec: resolved IP %s for %q is private or reserved", a.Unmap(), normHost)
		}
		if a.Is4In6() {
			a = a.Unmap()
		}
		if !policy.AllowPrivate && IsPrivateOrReservedAddr(a) {
			return nil, fmt.Errorf("netsec: resolved IP %s for %q is private or reserved", a, normHost)
		}
		pinned = append(pinned, a)
	}
	return pinned, nil
}

func verifyRemoteConnAddr(conn net.Conn) error {
	if conn == nil || conn.RemoteAddr() == nil {
		return errors.New("netsec: connection missing remote address")
	}
	rhost, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		return fmt.Errorf("netsec: malformed remote address %q: %w", conn.RemoteAddr().String(), err)
	}
	if IsPrivateOrReservedIP(rhost) {
		return fmt.Errorf("netsec: connected remote IP %q is private or reserved", rhost)
	}
	return nil
}

// policyRoundTripper enforces ValidateRemoteURL on the initial request before
// delegating to the underlying DNS-pinning *http.Transport.
type policyRoundTripper struct {
	base   *http.Transport
	policy URLPolicy
}

func (rt *policyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("netsec: nil request or URL")
	}
	if _, err := ValidateRemoteURL(req.URL.String(), rt.policy); err != nil {
		return nil, err
	}
	return rt.base.RoundTrip(req)
}

func (rt *policyRoundTripper) CloseIdleConnections() {
	if rt.base != nil {
		rt.base.CloseIdleConnections()
	}
}

// NewSafeHTTPClient builds an *http.Client with DNS pinning, URL validation on
// the initial hop and every redirect hop, cross-origin sensitive header
// stripping, and bounded redirect counts (maxRedirects < 0 defaults to 5;
// values above 10 are clamped to 10; 0 disables redirects).
func NewSafeHTTPClient(timeout time.Duration, policy URLPolicy, maxRedirects int) *http.Client {
	return newSafeHTTPClientWithLookup(timeout, policy, maxRedirects, net.DefaultResolver.LookupIPAddr)
}

func newSafeHTTPClientWithLookup(timeout time.Duration, policy URLPolicy, maxRedirects int, lookup lookupIPAddrFunc) *http.Client {
	if timeout <= 0 {
		timeout = DefaultDownloadTimeout
	} else if timeout > MaxDownloadTimeout {
		timeout = MaxDownloadTimeout
	}
	if maxRedirects < 0 {
		maxRedirects = DefaultMaxRedirects
	} else if maxRedirects > MaxAllowedRedirects {
		maxRedirects = MaxAllowedRedirects
	}

	tr := newSafeTransportWithLookup(policy, lookup)
	return &http.Client{
		Timeout:   timeout,
		Transport: &policyRoundTripper{base: tr, policy: policy},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("netsec: stopped after %d redirects", maxRedirects)
			}
			if req.Response != nil {
				if !isAllowedRedirectStatus(req.Response.StatusCode) {
					return fmt.Errorf("netsec: disallowed redirect status %d", req.Response.StatusCode)
				}
				if strings.TrimSpace(req.Response.Header.Get("Location")) == "" {
					return errors.New("netsec: redirect response missing Location header")
				}
			}
			if _, err := ValidateRemoteURL(req.URL.String(), policy); err != nil {
				return fmt.Errorf("netsec: redirect target rejected: %w", err)
			}
			if len(via) > 0 && !sameOrigin(via[len(via)-1].URL, req.URL) {
				stripCrossOriginHeaders(req.Header)
			}
			return nil
		},
	}
}

// NewWebhookHTTPClient constructs an *http.Client suitable for webhook
// delivery: it validates URLs, dials through the DNS-pinning transport, and
// never follows redirects (CheckRedirect returns http.ErrUseLastResponse).
func NewWebhookHTTPClient(timeout time.Duration, policy URLPolicy) *http.Client {
	if timeout <= 0 {
		timeout = DefaultWebhookTimeout
	} else if timeout > MaxDownloadTimeout {
		timeout = MaxDownloadTimeout
	}
	tr := NewSafeTransport(policy)
	return &http.Client{
		Timeout:   timeout,
		Transport: &policyRoundTripper{base: tr, policy: policy},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func isAllowedRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, // 301
		http.StatusFound,             // 302
		http.StatusSeeOther,          // 303
		http.StatusTemporaryRedirect, // 307
		http.StatusPermanentRedirect: // 308
		return true
	default:
		return false
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	sa := strings.ToLower(a.Scheme)
	sb := strings.ToLower(b.Scheme)
	if sa != sb {
		return false
	}
	if normalizeHost(a.Hostname()) != normalizeHost(b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

// stripCrossOriginHeaders removes all headers except stateless User-Agent and
// Accept when a redirect crosses scheme/host/port boundaries.
func stripCrossOriginHeaders(h http.Header) {
	ua := h.Values("User-Agent")
	accept := h.Values("Accept")
	for k := range h {
		delete(h, k)
	}
	if len(ua) > 0 {
		h["User-Agent"] = append([]string(nil), ua...)
	}
	if len(accept) > 0 {
		h["Accept"] = append([]string(nil), accept...)
	}
}
