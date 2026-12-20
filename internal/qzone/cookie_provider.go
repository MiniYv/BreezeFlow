package qzone

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// cookieCacheTTL keeps cookies briefly so repeated reads are cheap; the next
// lookup after expiry refreshes them automatically.
const cookieCacheTTL = 5 * time.Minute

type cookieCacheEntry struct {
	cookies map[string]string
	expires time.Time
}

type cookieProvider struct {
	d      *DynamicClient
	mu     sync.Mutex
	cache  map[string]cookieCacheEntry
	jar    http.CookieJar
	client *http.Client
}

func newCookieProvider(d *DynamicClient) *cookieProvider {
	jar, _ := cookiejar.New(nil)
	base := d.httpClient
	if base == nil {
		base = &http.Client{Timeout: 15 * time.Second}
	}
	client := *base
	if client.Timeout == 0 || client.Timeout > 10*time.Second {
		client.Timeout = 8 * time.Second
	}
	client.Jar = jar
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("qzone: too many cookie redirects")
		}
		return nil
	}
	return &cookieProvider{
		d:      d,
		cache:  map[string]cookieCacheEntry{},
		jar:    jar,
		client: &client,
	}
}

func normalizeCookieDomainHost(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.TrimPrefix(raw, "*.")
	raw = strings.TrimPrefix(raw, ".")
	raw = strings.TrimSuffix(raw, ".")
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

func isQQCookieHost(host string) bool {
	return host == "qq.com" || strings.HasSuffix(host, ".qq.com")
}

func cloneCookieMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// cookieExpiry returns a cookie's expiry time, zero for session cookies.
func cookieExpiry(c *http.Cookie, now time.Time) time.Time {
	if c.MaxAge > 0 {
		return now.Add(time.Duration(c.MaxAge) * time.Second)
	}
	if c.MaxAge < 0 {
		return now
	}
	if !c.Expires.IsZero() {
		return c.Expires
	}
	return time.Time{}
}

// collectRespCookies merges Set-Cookie values and tracks the earliest expiry so
// short-lived cookies are never cached longer than their remaining lifetime.
func collectRespCookies(resp *http.Response, out map[string]string, earliest *time.Time) {
	if resp == nil {
		return
	}
	now := time.Now()
	for _, c := range resp.Cookies() {
		if c.Name == "" || c.Value == "" {
			continue
		}
		exp := cookieExpiry(c, now)
		if c.MaxAge < 0 || (!c.Expires.IsZero() && c.Expires.Before(now)) {
			continue
		}
		out[c.Name] = c.Value
		if !exp.IsZero() && (earliest.IsZero() || exp.Before(*earliest)) {
			*earliest = exp
		}
	}
}

func validCookieHost(host string) error {
	if host == "" {
		return fmt.Errorf("empty cookie domain")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return fmt.Errorf("blocked cookie host %q", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return fmt.Errorf("blocked private cookie host %q", host)
		}
	}
	return nil
}

// Get returns cached cookies, or refreshes them from the native QQ jump for QQ
// domains or a direct HTTPS visit for other sites.
func (p *cookieProvider) Get(ctx context.Context, raw string) (map[string]string, error) {
	host := normalizeCookieDomainHost(raw)
	if err := validCookieHost(host); err != nil {
		return nil, err
	}
	p.mu.Lock()
	entry, ok := p.cache[host]
	p.mu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return cloneCookieMap(entry.cookies), nil
	}
	var out map[string]string
	var earliest time.Time
	var err error
	if isQQCookieHost(host) {
		out, earliest, err = p.refreshQQ(ctx, host)
	} else {
		out, earliest, err = p.refreshHTTP(ctx, host)
	}
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("qzone: no cookies found for domain %s", host)
	}
	out = cloneCookieMap(out)
	ttl := cookieCacheTTL
	if !earliest.IsZero() {
		until := time.Until(earliest) - time.Second
		if until <= 0 {
			ttl = 0
		} else if until < ttl {
			ttl = until
		}
	}
	if ttl > 0 {
		p.mu.Lock()
		p.cache[host] = cookieCacheEntry{cookies: cloneCookieMap(out), expires: time.Now().Add(ttl)}
		p.mu.Unlock()
	}
	return cloneCookieMap(out), nil
}

func (p *cookieProvider) refreshQQ(ctx context.Context, domain string) (map[string]string, time.Time, error) {
	out, earliest, err := p.qqJump(ctx, domain)
	if err == nil && len(out) > 0 {
		return out, earliest, nil
	}
	if domain == "qzone.qq.com" {
		if cl, cerr := p.d.client(ctx); cerr == nil && cl != nil {
			u := "o" + cl.Credential.UIN
			return map[string]string{
				"p_uin": u, "uin": u,
				"p_skey": cl.Credential.PSKey, "skey": cl.Credential.SKey,
			}, time.Time{}, nil
		}
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	return nil, time.Time{}, fmt.Errorf("qzone: no cookies for domain %s", domain)
}

// qqJump swaps the login clientKey for cookies on one QQ subdomain, collecting
// Set-Cookie from every redirect hop; p_skey is domain-scoped.
func (p *cookieProvider) qqJump(ctx context.Context, domain string) (map[string]string, time.Time, error) {
	clientKey, err := p.d.source.ClientKey(ctx)
	if err != nil || clientKey == "" {
		if err != nil {
			return nil, time.Time{}, err
		}
		return nil, time.Time{}, fmt.Errorf("qzone: empty client key for %s", domain)
	}
	uin := p.d.source.UIN()
	if uin == "" {
		return nil, time.Time{}, fmt.Errorf("qzone: empty uin for %s", domain)
	}
	u1 := "https://" + domain + "/" + uin + "/infocenter"
	endpoint := ptloginBase + "/jump?ptlang=1033&clientuin=" + url.QueryEscape(uin) +
		"&clientkey=" + url.QueryEscape(clientKey) +
		"&u1=" + url.QueryEscape(u1) + "&keyindex=19"
	cookies := map[string]string{}
	var earliest time.Time
	collect := func(resp *http.Response) {
		collectRespCookies(resp, cookies, &earliest)
	}
	client := *p.client
	client.Jar = nil
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("qzone: too many jump redirects for %s", domain)
		}
		collect(req.Response)
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36")
	req.Header.Set("Referer", u1)
	resp, err := client.Do(req)
	if resp != nil {
		collect(resp)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
	}
	if err != nil && len(cookies) == 0 {
		return nil, time.Time{}, err
	}
	if cookies["p_skey"] == "" {
		if ps, perr := p.d.source.PSKey(ctx, domain); perr == nil && ps != "" {
			cookies["p_skey"] = ps
		}
	}
	if cookies["p_uin"] == "" {
		cookies["p_uin"] = "o" + uin
	}
	if cookies["uin"] == "" {
		cookies["uin"] = "o" + uin
	}
	if len(cookies) == 0 {
		return nil, time.Time{}, fmt.Errorf("qzone: jump returned no cookies for %s", domain)
	}
	return cookies, earliest, nil
}

// refreshHTTP visits a third-party site with a persistent cookie jar and
// returns its current cookies. A later query after the cache TTL refreshes them.
func (p *cookieProvider) refreshHTTP(ctx context.Context, host string) (map[string]string, time.Time, error) {
	base, err := url.Parse("https://" + host + "/")
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := validCookieHost(base.Hostname()); err != nil {
		return nil, time.Time{}, err
	}
	out := map[string]string{}
	var earliest time.Time
	collectJar := func(u *url.URL) {
		if u == nil {
			return
		}
		for _, c := range p.jar.Cookies(u) {
			if c.Name != "" && c.Value != "" {
				out[c.Name] = c.Value
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36")
	client := *p.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("qzone: too many cookie redirects")
		}
		collectRespCookies(req.Response, out, &earliest)
		return nil
	}
	resp, err := client.Do(req)
	if resp != nil {
		collectRespCookies(resp, out, &earliest)
		if resp.Request != nil {
			collectJar(resp.Request.URL)
		}
		collectJar(base)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
	}
	if len(out) > 0 {
		return out, earliest, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	return nil, time.Time{}, fmt.Errorf("qzone: no cookies found for domain %s", host)
}
