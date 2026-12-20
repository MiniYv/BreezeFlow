package actions

import (
	"strings"
	"testing"
)

func TestNormalizeCookieDomain(t *testing.T) {
	cases := map[string]string{
		"":                      "qzone.qq.com",
		"qzone.qq.com":          "qzone.qq.com",
		"https://Example.com/a": "example.com",
		".ptlogin2.qq.com":      "ptlogin2.qq.com",
		"*.qun.qq.com":          "qun.qq.com",
	}
	for in, want := range cases {
		got, err := normalizeCookieDomain(in)
		if err != nil || got != want {
			t.Errorf("normalizeCookieDomain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := normalizeCookieDomain("bad domain"); err == nil {
		t.Fatal("domain with whitespace must be rejected")
	}
}

func TestGetCookiesOtherDomainDoesNotFallBackToQzone(t *testing.T) {
	prov := &fakeQzoneProvider{cookiesByDomain: map[string]map[string]string{
		"example.com": {"sessionid": "abc", "theme": "dark"},
	}}
	deps := &qzoneTestDeps{fakeDeps: &fakeDeps{online: true}, prov: prov}
	r := newRegistry(deps)

	res := call(t, r, "get_cookies", map[string]any{"domain": "https://example.com/path"})
	if res.Retcode != 0 {
		t.Fatalf("get_cookies example.com failed: %+v", res)
	}
	data := res.Data.(map[string]any)
	if data["cookies"] != "sessionid=abc; theme=dark" {
		t.Fatalf("cookies=%v", data["cookies"])
	}
	if data["bkn"] != "0" {
		t.Fatalf("bkn=%v want 0", data["bkn"])
	}
	if len(prov.cookieCalls) != 1 || prov.cookieCalls[0] != "example.com" {
		t.Fatalf("domain calls=%v", prov.cookieCalls)
	}

	// An arbitrary unknown domain must fail, never return Qzone cookies.
	res = call(t, r, "get_cookies", map[string]any{"domain": "123"})
	if res.Retcode != 100 || strings.Contains(res.Wording, "p_skey") {
		t.Fatalf("unknown domain must fail without Qzone fallback: %+v", res)
	}
	if len(prov.cookieCalls) != 2 || prov.cookieCalls[1] != "123" {
		t.Fatalf("unknown domain was not queried: %v", prov.cookieCalls)
	}
}

func TestGetCookiesDefaultsToQzone(t *testing.T) {
	prov := &fakeQzoneProvider{cookiesByDomain: map[string]map[string]string{
		"qzone.qq.com": {"skey": "s1", "p_skey": "p1", "uin": "o10001", "pt4_token": "t4"},
	}}
	deps := &qzoneTestDeps{fakeDeps: &fakeDeps{online: true}, prov: prov}
	r := newRegistry(deps)

	res := call(t, r, "get_cookies", map[string]any{})
	if res.Retcode != 0 {
		t.Fatalf("default get_cookies failed: %+v", res)
	}
	data := res.Data.(map[string]any)
	cookies, _ := data["cookies"].(string)
	for _, want := range []string{"skey=s1", "p_skey=p1", "uin=o10001", "pt4_token=t4"} {
		if !strings.Contains(cookies, want) {
			t.Errorf("cookies %q missing %q", cookies, want)
		}
	}
	if len(prov.cookieCalls) != 1 || prov.cookieCalls[0] != "qzone.qq.com" {
		t.Fatalf("default domain calls=%v", prov.cookieCalls)
	}
}
