package qzone

import (
	"context"
	"errors"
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

func TestFetchJumpSKeyReadsSKeyWithoutFollowingRedirect(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/jump" {
			http.NotFound(w, r)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "skey", Value: "testskey", Path: "/"})
		w.Header().Set("Location", "/after")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	old := ptloginBase
	ptloginBase = server.URL
	defer func() { ptloginBase = old }()
	skey, err := fetchJumpSKey(context.Background(), server.Client(), "42", "key")
	if err != nil {
		t.Fatal(err)
	}
	if skey != "testskey" {
		t.Fatalf("skey=%q", skey)
	}
	if hits != 1 {
		t.Fatalf("jump followed redirect, hits=%d", hits)
	}
}

func TestFetchJumpSKeyNotFoundMarksExpired(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("not found"))
	}))
	defer server.Close()
	old := ptloginBase
	ptloginBase = server.URL
	defer func() { ptloginBase = old }()
	if _, err := fetchJumpSKey(context.Background(), server.Client(), "42", "oldkey"); !errors.Is(err, errJumpKeyExpired) {
		t.Fatalf("err=%v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
