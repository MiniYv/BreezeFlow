package qzone

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
func (f *fakeCredentials) ClientKey(context.Context) (string, error) { f.calls++; return "client", nil }
func (f *fakeCredentials) ClientKeyForce(context.Context) (string, error) {
	f.calls++
	return "client", nil
}
func (f *fakeCredentials) SKey(context.Context, string, string) (string, error) {
	f.calls++
	return "sk", nil
}
func (f *fakeCredentials) PSKey(context.Context, string) (string, error) { f.calls++; return "ps", nil }

func TestDynamicClientRefreshesAndCachesCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" {
			t.Error("missing CGI cookie")
		}
		w.Write([]byte(`{"code":0,"data":{"ok":true}}`))
	}))
	defer server.Close()
	client := server.Client()
	cred := &fakeCredentials{cookies: map[string]string{"skey": "sk", "p_skey": "ps"}}
	d := NewDynamic(cred, client, server.URL, time.Minute)
	if _, err := d.List(context.Background(), "42", 0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.List(context.Background(), "42", 0, 1); err != nil {
		t.Fatal(err)
	}
	if cred.calls != 0 {
		t.Fatalf("credential fetches=%d", cred.calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
