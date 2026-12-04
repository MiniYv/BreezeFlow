package qzone

import (
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

type fakeCredentials struct {
	calls   int
	cookies map[string]string
}

func (f *fakeCredentials) UIN() string { return "42" }
func (f *fakeCredentials) Cookies(context.Context) (map[string]string, error) {
	if f.cookies != nil {
		return f.cookies, nil
	}
	return nil, fmt.Errorf("no cookies")
}
func (f *fakeCredentials) ClientKey(context.Context) (string, error)     { f.calls++; return "client", nil }
func (f *fakeCredentials) PSKey(context.Context, string) (string, error) { f.calls++; return "ps", nil }

func TestDynamicClientRefreshesAndCachesCredentials(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jump" {
			http.SetCookie(w, &http.Cookie{Name: "skey", Value: "sk"})
			return
		}
		if r.Header.Get("Cookie") == "" {
			t.Error("missing CGI cookie")
		}
		w.Write([]byte(`{"code":0,"data":{"ok":true}}`))
	}))
	defer server.Close()
	transport := server.Client().Transport
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		u, _ := url.Parse(server.URL)
		clone.URL.Scheme = u.Scheme
		clone.URL.Host = u.Host
		if req.URL.Host == "ssl.ptlogin2.qq.com" {
			clone.URL.Path = "/jump"
		}
		return transport.RoundTrip(clone)
	})}
	jar, _ := cookiejar.New(nil)
	client.Jar = jar
	cred := &fakeCredentials{}
	d := NewDynamic(cred, client, server.URL, time.Minute)
	if _, err := d.List(context.Background(), "42", 0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.List(context.Background(), "42", 0, 1); err != nil {
		t.Fatal(err)
	}
	if cred.calls != 2 {
		t.Fatalf("credential fetches=%d", cred.calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
