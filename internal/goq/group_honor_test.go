package main

import (
	"strings"
	"testing"
)

func TestHonorParseModernTalkative(t *testing.T) {
	a := &groupAtom{}
	body := []byte(`<html><script>window.__INITIAL_STATE__={"talkativeList":[{"uin":100000009,"name":"miniyv","avatar":"https://a/1","desc":"5"}],"actorList":[{"uin":1000000003,"name":"other","avatar":"https://a/2","desc":"9"}]};</script></html>`)
	got, err := a.honorParse(body, 1)
	if err != nil {
		t.Fatalf("talkative parse: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("talkative len=%d want 1", len(got))
	}
	item := got[0].(map[string]any)
	if item["uin"] != 100000009 || item["name"] != "miniyv" || item["desc"] != "5" {
		t.Fatalf("talkative item=%v", item)
	}

	got, err = a.honorParse(body, 2)
	if err != nil {
		t.Fatalf("actor parse: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("actor len=%d want 1", len(got))
	}
	item = got[0].(map[string]any)
	if item["uin"] != 1000000003 || item["name"] != "other" {
		t.Fatalf("actor item=%v", item)
	}
}

func TestHonorParseModernMissingStateIsError(t *testing.T) {
	a := &groupAtom{}
	if _, err := a.honorParse([]byte(`<html>login</html>`), 1); err == nil {
		t.Fatal("missing state must be an error, not an empty list")
	}
}

func TestHonorParseLegacyListAndError(t *testing.T) {
	a := &groupAtom{}
	body := []byte(`{"code":0,"data":{"continuous_list":[{"uin":"123","nick":"n","avatar":"av","desc":"d","day_count":7}]}}`)
	got, err := a.honorParseLegacy(body, "continuous_list")
	if err != nil {
		t.Fatalf("legacy parse: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("legacy len=%d want 1", len(got))
	}
	item := got[0].(map[string]any)
	if item["uin"] != 123 || item["name"] != "n" || item["day_count"] != 7 {
		t.Fatalf("legacy item=%v", item)
	}
	if _, err := a.honorParseLegacy([]byte(`{"code":-10001,"msg":"bad"}`), "emotion_list"); err == nil {
		t.Fatal("non-zero code must be an error")
	}
}

func TestHonorArgUinAndCookieMasking(t *testing.T) {
	if got := honorArgUin([]any{"100000009", 1}, 0, ""); got != "100000009" {
		t.Fatalf("string uin=%q", got)
	}
	if got := honorArgUin([]any{"100000009", 1, float64(1000000003)}, 2, "fallback"); got != "1000000003" {
		t.Fatalf("numeric uin=%q", got)
	}
	if got := honorArgUin([]any{"100000009", 1}, 2, "fallback"); got != "fallback" {
		t.Fatalf("fallback uin=%q", got)
	}
	if names := honorCookieNames("uin=o1; skey=secret; p_skey=secret2"); names != "uin,skey,p_skey" {
		t.Fatalf("cookie names=%q", names)
	}
	masked := honorMaskURL("https://qun.qq.com/cgi-bin/x?gc=1&bkn=1234567890&x=2")
	if strings.Contains(masked, "1234567890") || !strings.Contains(masked, "bkn=") {
		t.Fatalf("masked url=%q", masked)
	}
}
