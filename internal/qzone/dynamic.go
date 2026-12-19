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
	"strings"
	"sync"
	"time"

	"obrt/internal/netsec"
)

const qzoneMaxImageBytes = 16 << 20

// DynamicClient refreshes QQ credentials before the short-lived CGI client is used.
type DynamicClient struct {
	source         CredentialSource
	httpClient     *http.Client
	imageURLPolicy netsec.URLPolicy
	imageClient    *http.Client
	baseURL        string
	ttl            time.Duration
	mu             sync.Mutex
	cred           Credential
	expires        time.Time
}

func NewDynamic(source CredentialSource, httpClient *http.Client, baseURL string, ttl time.Duration) *DynamicClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &DynamicClient{source: source, httpClient: httpClient, baseURL: baseURL, ttl: ttl}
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

func fetchJumpSKey(ctx context.Context, base *http.Client, uin, clientKey string) (string, error) {
	u1 := "https://qzone.qq.com/" + uin + "/infocenter"
	endpoint := "https://ssl.ptlogin2.qq.com/jump?" + url.Values{"ptlang": {"1033"}, "clientuin": {uin}, "clientkey": {clientKey}, "u1": {u1}, "keyindex": {"19"}}.Encode()
	jar, err := cookiejar.New(nil)
	if err != nil {
		return "", err
	}
	client := *base
	client.Jar = jar
	client.CheckRedirect = func(_ *http.Request, via []*http.Request) error {
		if len(via) > 10 {
			return fmt.Errorf("qzone: too many authentication redirects")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36")
	req.Header.Set("Referer", u1)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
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
func (d *DynamicClient) Detail(ctx context.Context, u, t string, n int) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Detail(u, t, n) })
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
func (d *DynamicClient) UploadImage(ctx context.Context, source string) (Response, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return Response{}, fmt.Errorf("qzone: image source is required")
	}
	var data []byte
	var err error
	lower := strings.ToLower(source)
	switch {
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		data, _, err = netsec.SafeGetBytes(ctx, source, netsec.DownloadOptions{
			Policy:   d.imageURLPolicy,
			Timeout:  30 * time.Second,
			MaxBytes: qzoneMaxImageBytes,
			Client:   d.imageClient,
		})
	case strings.HasPrefix(lower, "data:"):
		parts := strings.SplitN(source, ",", 2)
		if len(parts) != 2 {
			return Response{}, fmt.Errorf("qzone: invalid image data URI")
		}
		if base64.StdEncoding.DecodedLen(len(parts[1])) > qzoneMaxImageBytes+4 {
			return Response{}, fmt.Errorf("qzone: image size must be between 1 and %d bytes", qzoneMaxImageBytes)
		}
		data, err = base64.StdEncoding.DecodeString(parts[1])
	case strings.HasPrefix(lower, "base64://"):
		payload := source[len("base64://"):]
		if base64.StdEncoding.DecodedLen(len(payload)) > qzoneMaxImageBytes+4 {
			return Response{}, fmt.Errorf("qzone: image size must be between 1 and %d bytes", qzoneMaxImageBytes)
		}
		data, err = base64.StdEncoding.DecodeString(payload)
	case strings.HasPrefix(lower, "file://"):
		var safePath string
		safePath, err = netsec.ResolveSafeLocalFile(source, netsec.LocalFilePolicy{
			AllowLocalFileAccess: true,
			MaxBytes:             qzoneMaxImageBytes,
		})
		if err == nil {
			data, err = os.ReadFile(safePath)
		}
	default:
		var safePath string
		safePath, err = netsec.ResolveSafeLocalFile(source, netsec.LocalFilePolicy{
			AllowLocalFileAccess: true,
			MaxBytes:             qzoneMaxImageBytes,
		})
		if err == nil {
			data, err = os.ReadFile(safePath)
		} else if !errors.Is(err, netsec.ErrPathBlocked) && errors.Is(err, os.ErrNotExist) {
			if base64.StdEncoding.DecodedLen(len(source)) > qzoneMaxImageBytes+4 {
				return Response{}, fmt.Errorf("qzone: image size must be between 1 and %d bytes", qzoneMaxImageBytes)
			}
			data, err = base64.StdEncoding.DecodeString(source)
		}
	}
	if err != nil {
		return Response{}, err
	}
	if len(data) == 0 || len(data) > qzoneMaxImageBytes {
		return Response{}, fmt.Errorf("qzone: image size must be between 1 and %d bytes", qzoneMaxImageBytes)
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
func (d *DynamicClient) Reply(ctx context.Context, u, t, x, c, cu, n string) (Response, error) {
	return d.call(ctx, func(cl *Client) (Response, error) { return cl.Reply(u, t, x, c, cu, n) })
}
func (d *DynamicClient) Rights(ctx context.Context, t string, r int, a []string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Rights(t, r, a) })
}
