package qzone

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func testClient(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	s := httptest.NewServer(h)
	return NewClient(Credential{UIN: "123", SKey: "abc", PSKey: "p s"}, s.Client(), s.URL), s
}

func TestCredential(t *testing.T) {
	c := Credential{UIN: "123", SKey: "abc", PSKey: "ps"}
	if c.BKN() != 5863720 {
		t.Fatalf("bkn=%d", c.BKN())
	}
	if got := c.Cookie(); got != "p_uin=o123; p_skey=ps; skey=abc; uin=o123" {
		t.Fatal(got)
	}
}

func TestDecodeJSONP(t *testing.T) {
	for _, in := range []string{`{"code":0}`, `_Callback({"code":0})`, `back({"code":0})`, `x=1; back({"code":0})back({"code":0,"message":"ok"})`} {
		if _, err := DecodeJSONP([]byte(in)); err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, err := DecodeJSONP([]byte("")); err == nil {
		t.Error("empty response accepted")
	}
}

func TestDecodeJSONPWithClosingParenInBody(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantMsg string
	}{
		{
			name:    "emoticon and parens in message",
			raw:     `_Callback({"code":0,"message":"hello (world) :)"})`,
			wantMsg: "hello (world) :)",
		},
		{
			name:    "nested object with parens",
			raw:     `back({"code":0,"message":"smile :)","data":{"con":"text (a) and (b)","nested":{"k":"v)"}}});`,
			wantMsg: "smile :)",
		},
		{
			name:    "trailing js call after callback",
			raw:     `_Callback({"code":0,"message":"done (ok)"}); void(0);`,
			wantMsg: "done (ok)",
		},
		{
			name:    "multiple callbacks last contains parens",
			raw:     `x=1; back({"code":0})back({"code":0,"message":"ok (yes)"})`,
			wantMsg: "ok (yes)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plain, err := DecodeJSONP([]byte(tc.raw))
			if err != nil {
				t.Fatalf("DecodeJSONP(%q) failed: %v", tc.raw, err)
			}
			var got map[string]any
			if err := json.Unmarshal(plain, &got); err != nil {
				t.Fatalf("unmarshal %q: %v", string(plain), err)
			}
			if got["message"] != tc.wantMsg {
				t.Fatalf("message=%v want %q (raw json=%s)", got["message"], tc.wantMsg, string(plain))
			}
		})
	}
}

func TestListFormAndJSONP(t *testing.T) {
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.Contains(r.URL.Path, "emotion_cgi_msglist_v6") {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Cookie") != "p_uin=o123; p_skey=p s; skey=abc; uin=o123" {
			t.Errorf("cookie %q", r.Header.Get("Cookie"))
		}
		b, _ := io.ReadAll(r.Body)
		f, _ := url.ParseQuery(string(b))
		for k, v := range map[string]string{"uin": "9", "pos": "2", "num": "5", "format": "json"} {
			if f.Get(k) != v {
				t.Errorf("%s=%q", k, f.Get(k))
			}
		}
		if r.URL.Query().Get("g_tk") != "193500136" {
			t.Errorf("gtk %s", r.URL.Query().Get("g_tk"))
		}
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, `back({"code":0,"data":{"ok":true}})`)
	})
	defer s.Close()
	r, err := c.List("9", 2, 5)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]bool
	if err := json.Unmarshal(r.Data, &d); err != nil || !d["ok"] {
		t.Fatalf("data=%s err=%v", r.Data, err)
	}
}

func TestMethodsEncodeArguments(t *testing.T) {
	var paths []string
	var hosts []string
	var forms []url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		hosts = append(hosts, r.Host)
		b, _ := io.ReadAll(r.Body)
		f, _ := url.ParseQuery(string(b))
		forms = append(forms, f)
		if r.URL.Path == pathDetail {
			if r.Method != http.MethodGet || r.URL.Query().Get("uin") != "123" || r.URL.Query().Get("need_right") != "1" {
				t.Errorf("detail request method/query: %s %v", r.Method, r.URL.Query())
			}
			io.WriteString(w, `{"code":0,"tid":"t","uin":"123","content":"old"}`)
			return
		}
		io.WriteString(w, `{"code":0}`)
	})
	defer s.Close()
	if _, e := c.PublishText("a&b", 16, []string{"1", "2"}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.PublishFull("x", 1, nil, []string{"r1", "r2"}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.UploadImageBytes([]byte("img")); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Like("9", "t", 7); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Unlike("9", "t", 7); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Comment("9", "t", "hi", ""); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Reply("9", "t", "hi", "c", "8", "N"); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Delete("t"); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Rights("t", 128, []string{"7", "8"}); e != nil {
		t.Fatal(e)
	}
	if len(paths) != 10 || paths[0] != pathPublish || paths[2] != pathUpload || paths[9] != pathRights || forms[0].Get("con") != "a&b" || forms[0].Get("syn_tweet_verson") != "1" || forms[0].Get("ugc_right") != "16" || forms[1].Get("richval") != "r1\tr2" || forms[2].Get("base64") != "1" || forms[3].Get("opuin") != "9" || forms[5].Get("topicId") != "9_t__1" || forms[5].Get("format") != "json" || !strings.Contains(forms[6].Get("content"), "@{uin:8,nick:N,auto:1}") || forms[9].Get("allow_uins") != "7|8" || forms[9].Get("pic_bo") != "" || hosts[2] == "" {
		t.Fatalf("paths=%v hosts=%v forms=%v", paths, hosts, forms)
	}
}

func TestErrors(t *testing.T) {
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500); io.WriteString(w, "bad") })
	defer s.Close()
	if _, err := c.List("1", 0, 1); err == nil || !strings.Contains(err.Error(), "HTTP") {
		t.Fatal(err)
	}
	c, s = testClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"code":1000,"message":"expired"}`) })
	defer s.Close()
	r, err := c.List("1", 0, 1)
	if err == nil || r.Code != 1000 || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("r=%+v err=%v", r, err)
	}
	c, s = testClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>") })
	defer s.Close()
	if _, err := c.List("1", 0, 1); err == nil {
		t.Fatal("invalid body accepted")
	}
}
