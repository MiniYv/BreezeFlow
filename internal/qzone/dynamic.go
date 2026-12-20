package qzone

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DynamicClient refreshes QQ credentials before the short-lived CGI client is used.
type DynamicClient struct {
	source     CredentialSource
	httpClient *http.Client
	baseURL    string
	ttl        time.Duration
	mu         sync.Mutex
	cred       Credential
	expires    time.Time
	cookies    *cookieProvider
}

func NewDynamic(source CredentialSource, httpClient *http.Client, baseURL string, ttl time.Duration) *DynamicClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	d := &DynamicClient{source: source, httpClient: httpClient, baseURL: baseURL, ttl: ttl}
	d.cookies = newCookieProvider(d)
	return d
}

func readSKey(resp *http.Response) string {
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "skey" && cookie.Value != "" {
			return cookie.Value
		}
	}
	for _, line := range resp.Header.Values("Set-Cookie") {
		// A proxy may fold multiple cookies or expose attributes before the
		// target pair. Search cookie boundaries instead of requiring line start.
		for _, part := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ';' }) {
			part = strings.TrimSpace(part)
			if !strings.HasPrefix(part, "skey=") {
				continue
			}
			value := strings.TrimPrefix(part, "skey=")
			if value != "" {
				return value
			}
		}
	}
	return ""
}

// errJumpKeyExpired marks a jump response that produced no skey because the
// login client key has expired (ptlogin answers 404 in that case).
var errJumpKeyExpired = errors.New("qzone: jump auth client key expired")

// ptloginBase is a variable so tests can point the jump at a local server.
var ptloginBase = "https://ssl.ptlogin2.qq.com"

// timerDiag logs timer flow evidence only when a diagnostic env var is set.
func timerDiag(format string, args ...any) {
	if os.Getenv("BF_QZONE_DIAG") == "" && os.Getenv("BF_QZONE_TIMER_DIAG") == "" && os.Getenv("BF_GOQ_DIAG") == "" {
		return
	}
	diagLog("timer " + fmt.Sprintf(format, args...))
}

// diagLog appends jump diagnostics when BF_QZONE_DIAG/BF_GOQ_DIAG names a file.
func diagLog(s string) {
	p := os.Getenv("BF_QZONE_DIAG")
	if p == "" {
		p = os.Getenv("BF_GOQ_DIAG")
	}
	if p == "" {
		p = filepath.Join(os.TempDir(), "qzone-diag.log")
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(fmt.Sprintf("%d %s\n", os.Getpid(), s))
}

func bodyHead(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

func fetchJumpSKey(ctx context.Context, base *http.Client, uin, clientKey string) (string, error) {
	u1 := "https://qzone.qq.com/" + uin + "/infocenter"
	// Match qzoneSKeySync's parameter order; ptlogin may be order-sensitive.
	endpoint := ptloginBase + "/jump?ptlang=1033&clientuin=" + url.QueryEscape(uin) +
		"&clientkey=" + url.QueryEscape(clientKey) +
		"&u1=" + url.QueryEscape(u1) + "&keyindex=19"
	jar, err := cookiejar.New(nil)
	if err != nil {
		return "", err
	}
	client := *base
	client.Jar = jar
	// Do not follow the jump redirect: skey arrives on the 302 response itself
	// and the redirect target can 404, which used to be mistaken for a stale key.
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36")
	req.Header.Set("Referer", u1)
	resp, err := client.Do(req)
	if err != nil {
		diagLog(fmt.Sprintf("fetchJumpSKey url=%s transport err=%v", endpoint, err))
		return "", err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	diagLog(fmt.Sprintf("fetchJumpSKey url=%s status=%s setCookieN=%d body=%q",
		endpoint, resp.Status, len(resp.Header.Values("Set-Cookie")), bodyHead(body, 200)))
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%w (status=%s)", errJumpKeyExpired, resp.Status)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "skey" {
			return cookie.Value, nil
		}
	}
	for _, raw := range resp.Header.Values("Set-Cookie") {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' }) {
			if strings.HasPrefix(strings.TrimSpace(part), "skey=") {
				return strings.TrimPrefix(strings.TrimSpace(part), "skey="), nil
			}
		}
	}
	for _, cookieURL := range []string{u1, "https://ptlogin2.qzone.qq.com/", "https://qzone.qq.com/", "https://ssl.ptlogin2.qq.com/"} {
		if target, parseErr := url.Parse(cookieURL); parseErr == nil {
			for _, cookie := range jar.Cookies(target) {
				if cookie.Name == "skey" {
					return cookie.Value, nil
				}
			}
		}
	}
	return "", fmt.Errorf("qzone: jump auth finished without skey (status=%s)", resp.Status)
}

func (d *DynamicClient) client(ctx context.Context) (*Client, error) {
	d.mu.Lock()
	if d.cred.SKey != "" && d.cred.PSKey != "" && time.Now().Before(d.expires) {
		c := NewClient(d.cred, d.httpClient, d.baseURL)
		c.UploadBaseURL = defaultUploadURL
		c.UserBaseURL = defaultUserURL
		c.TaotaoBaseURL = defaultTaotaoURL
		d.mu.Unlock()
		return c, nil
	}
	d.mu.Unlock()
	if d.source == nil {
		return nil, fmt.Errorf("qzone: credential source unavailable")
	}
	cookies, cookieErr := d.source.Cookies(ctx)
	if cookieErr == nil {
		// QQ may expose only p_skey in the Electron cookie store. p_skey is
		// sufficient for g_tk; keep the session usable without a browser skey.
		skey := cookies["skey"]
		pskey := cookies["p_skey"]
		if skey != "" || pskey != "" {
			if skey == "" {
				skey = pskey
			}
			if pskey == "" {
				pskey = skey
			}
			cred := Credential{UIN: d.source.UIN(), SKey: skey, PSKey: pskey}
			d.mu.Lock()
			d.cred = cred
			d.expires = time.Now().Add(d.ttl)
			d.mu.Unlock()
			c := NewClient(cred, d.httpClient, d.baseURL)
			c.UploadBaseURL = defaultUploadURL
			c.UserBaseURL = defaultUserURL
			c.TaotaoBaseURL = defaultTaotaoURL
			return c, nil
		}
	}
	key, err := d.source.ClientKey(ctx)
	if err != nil {
		if cookieErr != nil {
			return nil, fmt.Errorf("qzone: cookies unavailable: %v; client key: %w", cookieErr, err)
		}
		return nil, err
	}
	ps, err := d.source.PSKey(ctx, "qzone.qq.com")
	if err != nil {
		return nil, err
	}
	skey, err := fetchJumpSKey(ctx, d.httpClient, d.source.UIN(), key)
	if errors.Is(err, errJumpKeyExpired) {
		// The cached client key is stale: force a fresh fetch and retry the
		// jump once so a single expired key cannot wedge the send path.
		fresh, ferr := d.source.ClientKeyForce(ctx)
		diagLog(fmt.Sprintf("qzone jump retry oldKey=%s freshKey=%s changed=%v forceErr=%v",
			key, fresh, fresh != key, ferr))
		if ferr == nil && fresh != "" {
			skey, err = fetchJumpSKey(ctx, d.httpClient, d.source.UIN(), fresh)
		}
	}
	if err != nil {
		return nil, err
	}
	cred := Credential{UIN: d.source.UIN(), SKey: skey, PSKey: ps}
	d.mu.Lock()
	d.cred = cred
	d.expires = time.Now().Add(d.ttl)
	d.mu.Unlock()
	c := NewClient(cred, d.httpClient, d.baseURL)
	c.UploadBaseURL = defaultUploadURL
	c.UserBaseURL = defaultUserURL
	c.TaotaoBaseURL = defaultTaotaoURL
	return c, nil
}

func (d *DynamicClient) call(ctx context.Context, fn func(*Client) (Response, error)) (Response, error) {
	c, err := d.client(ctx)
	if err != nil {
		return Response{}, err
	}
	r, err := fn(c)
	if err != nil && r.Code != 0 {
		d.mu.Lock()
		d.expires = time.Time{}
		d.mu.Unlock()
	}
	return r, err
}
func (d *DynamicClient) List(ctx context.Context, u string, p, n int) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.List(u, p, n) })
}
func (d *DynamicClient) Detail(ctx context.Context, u, t string, p, n int) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Detail(u, t, p, n) })
}
func (d *DynamicClient) Profile(ctx context.Context, u string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Profile(u) })
}
func (d *DynamicClient) PublishText(ctx context.Context, x string, r int, a []string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.PublishText(x, r, a) })
}
func (d *DynamicClient) PublishFull(ctx context.Context, x string, r int, a, v []string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.PublishFull(x, r, a, v) })
}
func (d *DynamicClient) PublishScheduled(ctx context.Context, x string, r int, a, v []string, at int64) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.PublishScheduled(x, r, a, v, at) })
}
func (d *DynamicClient) UploadImage(ctx context.Context, source string) (Response, error) {
	var data []byte
	var err error
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if reqErr != nil {
			return Response{}, reqErr
		}
		resp, getErr := d.httpClient.Do(req)
		if getErr != nil {
			return Response{}, getErr
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return Response{}, fmt.Errorf("qzone: image HTTP %s", resp.Status)
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	} else {
		data, err = os.ReadFile(source)
		if err != nil {
			if strings.HasPrefix(source, "data:") {
				parts := strings.SplitN(source, ",", 2)
				if len(parts) != 2 {
					return Response{}, err
				}
				data, err = base64.StdEncoding.DecodeString(parts[1])
			} else {
				data, err = base64.StdEncoding.DecodeString(source)
			}
		}
	}
	if err != nil {
		return Response{}, err
	}
	if len(data) == 0 || len(data) > 16<<20 {
		return Response{}, fmt.Errorf("qzone: image size must be between 1 and 16777216 bytes")
	}
	return d.call(ctx, func(c *Client) (Response, error) { return c.UploadImageBytes(data) })
}
func (d *DynamicClient) Delete(ctx context.Context, t string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Delete(t) })
}
func (d *DynamicClient) Like(ctx context.Context, u, t string, a int64, unlike bool) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) {
		if unlike {
			return c.Unlike(u, t, a)
		}
		return c.Like(u, t, a)
	})
}
func (d *DynamicClient) Comment(ctx context.Context, u, t, x, r string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Comment(u, t, x, r) })
}
func (d *DynamicClient) Reply(ctx context.Context, u, t, x, c, cu, ru, n string) (Response, error) {
	return d.call(ctx, func(cl *Client) (Response, error) { return cl.Reply(u, t, x, c, cu, ru, n) })
}
func (d *DynamicClient) Rights(ctx context.Context, t string, r int, a []string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Rights(t, r, a) })
}

func (d *DynamicClient) Visitors(ctx context.Context, blocked bool, mask, mod, clear, fupdate, pos, num int, cursor string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) {
		return c.Visitors(blocked, mask, mod, clear, fupdate, pos, num, cursor)
	})
}

// FriendFeeds reads the friends timeline and retries once on a transport or CGI
// failure, matching the read-path resilience the other qzone reads rely on.
func (d *DynamicClient) FriendFeeds(ctx context.Context, pageNum, count int, cursor string) (Response, error) {
	res, err := d.call(ctx, func(c *Client) (Response, error) {
		return c.FriendFeeds(pageNum, count, cursor)
	})
	if err == nil {
		return res, nil
	}
	return d.call(ctx, func(c *Client) (Response, error) {
		return c.FriendFeeds(pageNum, count, cursor)
	})
}

func (d *DynamicClient) HomeFeeds(ctx context.Context, targetUin, cursor string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.HomeFeeds(targetUin, cursor) })
}

func (d *DynamicClient) PublicFeeds(ctx context.Context, cursor string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.PublicFeeds(cursor) })
}

// CookieString returns the login cookie line and its CSRF token, resolving the
// credential through the same path the CGI client uses (including jump fallback).
func (d *DynamicClient) CookieString(ctx context.Context) (string, string, error) {
	cl, err := d.client(ctx)
	if err != nil {
		return "", "", err
	}
	return cl.Credential.Cookie(), fmt.Sprintf("%d", cl.Credential.BKN()), nil
}

// CookiesForDomain delegates to the cookie provider, which caches each domain
// for a short TTL and refreshes QQ domains via jump/pskey and other domains via
// an automatic HTTPS cookie jar.
func (d *DynamicClient) CookiesForDomain(ctx context.Context, domain string) (map[string]string, error) {
	if d.cookies == nil {
		d.cookies = newCookieProvider(d)
	}
	return d.cookies.Get(ctx, domain)
}
