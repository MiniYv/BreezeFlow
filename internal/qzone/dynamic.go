package qzone

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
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

func (d *DynamicClient) client(ctx context.Context) (*Client, error) {
	d.mu.Lock()
	if d.cred.SKey != "" && d.cred.PSKey != "" && time.Now().Before(d.expires) {
		c := NewClient(d.cred, d.httpClient, d.baseURL)
		d.mu.Unlock()
		return c, nil
	}
	d.mu.Unlock()
	if d.source == nil {
		return nil, fmt.Errorf("qzone: credential source unavailable")
	}
	cookies, cookieErr := d.source.Cookies(ctx)
	if cookieErr == nil && cookies["skey"] != "" {
		cred := Credential{UIN: d.source.UIN(), SKey: cookies["skey"], PSKey: cookies["p_skey"]}
		if cred.PSKey == "" {
			cred.PSKey = cred.SKey
		}
		d.mu.Lock()
		d.cred = cred
		d.expires = time.Now().Add(d.ttl)
		d.mu.Unlock()
		return NewClient(cred, d.httpClient, d.baseURL), nil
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
	// Read the first redirect response because the login cookie is set there.
	u1 := "https://qzone.qq.com/" + d.source.UIN() + "/infocenter"
	u := "https://ssl.ptlogin2.qq.com/jump?ptlang=1033&clientuin=" + url.QueryEscape(d.source.UIN()) + "&clientkey=" + url.QueryEscape(key) + "&u1=" + url.QueryEscape(u1) + "&keyindex=19"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	client := *d.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	var skey string
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "skey" {
			skey = cookie.Value
		}
	}
	if skey == "" {
		return nil, fmt.Errorf("qzone: jump response did not set skey")
	}
	cred := Credential{UIN: d.source.UIN(), SKey: skey, PSKey: ps}
	d.mu.Lock()
	d.cred = cred
	d.expires = time.Now().Add(d.ttl)
	d.mu.Unlock()
	return NewClient(cred, d.httpClient, d.baseURL), nil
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
func (d *DynamicClient) Reply(ctx context.Context, u, t, x, c, cu, n string) (Response, error) {
	return d.call(ctx, func(cl *Client) (Response, error) { return cl.Reply(u, t, x, c, cu, n) })
}
func (d *DynamicClient) Rights(ctx context.Context, t string, r int, a []string) (Response, error) {
	return d.call(ctx, func(c *Client) (Response, error) { return c.Rights(t, r, a) })
}
