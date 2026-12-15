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

func TestDecodeJSONPPayloadWithParensAndSuffix(t *testing.T) {
	cases := []string{
		// A ')' inside a string must not end the wrapper early.
		`_Callback({"code":0,"data":{"text":"hello (smile) ok","list":[1,{"k":")"}]}})`,
		// A trailing semicolon and whitespace around the callback are tolerated.
		`_Callback( {"code":0,"data":{"ok":true}} );`,
		// An unknown callback name is stripped the same way.
		`_Callback_123({"code":0,"data":{"v":[1,2,3]}})`,
		// A UTF-8 BOM before the wrapper.
		"\xEF\xBB\xBF_Callback({\"code\":0})",
	}
	for _, in := range cases {
		out, err := DecodeJSONP([]byte(in))
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		var probe map[string]any
		if err := json.Unmarshal(out, &probe); err != nil || probe["code"] != float64(0) {
			t.Errorf("%q: out=%s err=%v", in, out, err)
		}
	}
}

func TestDecodeJSONPTruncatesLongError(t *testing.T) {
	long := "_Callback(" + strings.Repeat("x", 2048) + ")"
	_, err := DecodeJSONP([]byte(long))
	if err == nil {
		t.Fatal("garbage wrapper accepted")
	}
	if len(err.Error()) > 400 {
		t.Fatalf("error echoes the raw body instead of truncating: len=%d", len(err.Error()))
	}
	if strings.Contains(err.Error(), strings.Repeat("x", 2048)) {
		t.Fatal("raw body leaked into the error")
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
	if _, e := c.Reply("9", "t", "hi", "c", "8", "", "N"); e != nil {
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

// TestDecodeJSONPRealMsglist guards against regressing the JSONP decoder on a
// real multi-feed msglist reply: a balanced-span parser must keep the full
// msglist instead of failing on the callback wrapper.
func TestDecodeJSONPRealMsglist(t *testing.T) {
	body := `_Callback({"auth_flag":0,"censor_count":0,"censor_flag":0,"censor_total":0,"cginame":2,"code":0,"logininfo":{"name":"testuser","uin":10001},"mentioncount":0,"message":"","msglist":[{"certified":0,"cmtnum":1,"commentlist":[{"IsPasswordLuckyMoneyCmtRight":"","abledel":0,"content":"心是你的，人是谁的？","createTime":"2026年11月26日","createTime2":"2026-11-26 07:27:11","create_time":1795649231,"name":"鲸鲸","private":0,"reply_num":0,"source_name":"","source_url":"","t2_source":1,"t2_subtype":1,"t2_termtype":0,"tid":1,"uin":3216913557}],"conlist":[{"con":"心はずっと君のものだよ。","type":2}],"content":"心はずっと君のものだよ。","createTime":"2026年11月26日","created_time":1795637186,"editMask":4294967294,"fwdnum":0,"has_more_con":0,"isEditable":1,"issigin":0,"lastmodify":0,"lbs":{"id":"","idname":"","name":"","pos_x":"","pos_y":""},"name":"testuser","pic_template":"","right":1,"rt_sum":0,"secret":0,"source_appid":"","source_name":"","source_url":"","t1_source":1,"t1_subtype":3,"t1_termtype":255,"tid":"2cc3710bc23f076be5000a00","ugc_right":1,"uin":10001,"wbid":0},{"certified":0,"cmtnum":2,"commentlist":[{"IsPasswordLuckyMoneyCmtRight":"","abledel":0,"content":"心是你的，人怕不是早跑没影了","createTime":"2026年11月21日","createTime2":"2026-11-21 08:02:31","create_time":1795219351,"name":"鲸鲸","private":0,"reply_num":0,"source_name":"","source_url":"","t2_source":1,"t2_subtype":1,"t2_termtype":0,"tid":1,"uin":3216913557},{"IsPasswordLuckyMoneyCmtRight":"","abledel":0,"content":"傻逼吧","createTime":"2026年11月22日","createTime2":"2026-11-22 21:54:58","create_time":1795355698,"name":"昏镜重磨","private":0,"reply_num":0,"source_name":"","source_url":"","stored_extend_info":[{"k":"from_tab","v":"1"},{"k":"qimei36","v":"2d7bac768e11f9a1f04df2c810001ed19713"}],"t2_source":1,"t2_subtype":0,"t2_termtype":2,"tid":2,"uin":3109424556}],"conlist":[{"con":"心はずっと君のものだよ。","type":2}],"content":"心はずっと君のものだよ。","createTime":"2026年11月19日","created_time":1795059625,"editMask":4294967294,"fwdnum":0,"has_more_con":0,"isEditable":1,"issigin":0,"lastmodify":0,"lbs":{"id":"","idname":"","name":"","pos_x":"","pos_y":""},"name":"testuser","pic_template":"","right":1,"rt_sum":0,"secret":0,"source_appid":"","source_name":"","source_url":"","t1_source":1,"t1_subtype":3,"t1_termtype":255,"tid":"2cc3710ba96ffe6aaa1d0b00","ugc_right":1,"uin":10001,"wbid":0}],"uin":10001})`
	out, err := DecodeJSONP([]byte(body))
	if err != nil {
		t.Fatalf("DecodeJSONP failed on real msglist body: %v\nlen=%d\nbody tail=%.200q", err, len(body), body[len(body)-200:])
	}
	if !strings.Contains(string(out), `"msglist"`) {
		t.Fatalf("decoded payload lost msglist: %.200q", out)
	}
}
