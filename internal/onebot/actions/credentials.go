package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// CookieData is the raw credential snapshot returned by the active QQ session.
type CookieData struct {
	UIN     int64
	SKey    string
	PSKey   string
	Cookies map[string]string
}

type credentialDeps interface {
	Credentials(ctx context.Context, domain string) (CookieData, error)
}

// ComputeBKN derives the QQ CSRF token (bkn / g_tk) from skey or p_skey.
func ComputeBKN(key string) int64 {
	var h uint32 = 5381
	for i := 0; i < len(key); i++ {
		h = h*33 + uint32(key[i])
	}
	return int64(h & 0x7fffffff)
}

func credentialActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_cookies", Category: "账号", Summary: "获取指定域名的 Cookies",
				Params: []ParamDoc{
					{Name: "domain", Type: "string", Desc: "目标域名，如 qzone.qq.com，留空使用默认域"},
				},
				Returns: "{ cookies }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runGetCookies(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "get_csrf_token", Category: "账号", Summary: "获取 CSRF Token (bkn)",
				Params: []ParamDoc{
					{Name: "domain", Type: "string", Desc: "可选目标域名，指定时优先基于该域 p_skey 计算"},
				},
				Returns: "{ token }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runGetCSRFToken(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "get_credentials", Category: "账号", Summary: "获取 QQ 相关接口凭证（Cookies 与 CSRF Token）",
				Params: []ParamDoc{
					{Name: "domain", Type: "string", Desc: "目标域名，如 qzone.qq.com，留空使用默认域"},
				},
				Returns: "{ cookies, csrf_token }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runGetCredentials(ctx, deps, p)
			},
		},
	}
}

func parseCredentialDomain(p map[string]json.RawMessage) (string, error) {
	b := actionkit.New(p)
	raw, _ := b.Str("domain")
	if b.Failed() {
		return "", fmt.Errorf("%s", b.Error())
	}
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return "", nil
	}
	if len(d) > 253 || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") || strings.Contains(d, "..") {
		return "", fmt.Errorf("domain: invalid hostname")
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
			return "", fmt.Errorf("domain: invalid hostname")
		}
	}
	return d, nil
}

func fetchCredentialSnapshot(ctx context.Context, deps Deps, domain string) (CookieData, model.ActionResult, bool) {
	provider, ok := deps.(credentialDeps)
	if !ok {
		return CookieData{}, model.Fail(model.RetFailed, "credentials provider unavailable"), false
	}
	data, err := provider.Credentials(ctx, domain)
	if err != nil {
		return CookieData{}, hostFailure(err), false
	}
	if data.UIN <= 0 {
		data.UIN = deps.SelfID()
	}
	return data, model.ActionResult{}, true
}

func runGetCookies(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	domain, err := parseCredentialDomain(p)
	if err != nil {
		return model.Fail(model.RetBadRequest, "%s", err.Error())
	}
	data, failRes, ok := fetchCredentialSnapshot(ctx, deps, domain)
	if !ok {
		return failRes
	}
	cookies := formatCookies(data)
	if cookies == "" {
		return model.Fail(model.RetFailed, "cookies unavailable")
	}
	return model.OK(map[string]any{"cookies": cookies})
}

func runGetCSRFToken(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	domain, err := parseCredentialDomain(p)
	if err != nil {
		return model.Fail(model.RetBadRequest, "%s", err.Error())
	}
	data, failRes, ok := fetchCredentialSnapshot(ctx, deps, domain)
	if !ok {
		return failRes
	}
	key := pickCSRFKey(data, domain)
	if key == "" {
		return model.Fail(model.RetFailed, "csrf token unavailable")
	}
	return model.OK(map[string]any{"token": ComputeBKN(key)})
}

func runGetCredentials(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	domain, err := parseCredentialDomain(p)
	if err != nil {
		return model.Fail(model.RetBadRequest, "%s", err.Error())
	}
	data, failRes, ok := fetchCredentialSnapshot(ctx, deps, domain)
	if !ok {
		return failRes
	}
	cookies := formatCookies(data)
	key := pickCSRFKey(data, domain)
	if cookies == "" || key == "" {
		return model.Fail(model.RetFailed, "credentials unavailable")
	}
	return model.OK(map[string]any{
		"cookies":    cookies,
		"csrf_token": ComputeBKN(key),
	})
}

func pickCSRFKey(data CookieData, domain string) string {
	if domain != "" {
		if data.PSKey != "" {
			return data.PSKey
		}
		return data.SKey
	}
	if data.SKey != "" {
		return data.SKey
	}
	return data.PSKey
}

func sanitizeCookieToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ';' || r == 0 {
			return -1
		}
		return r
	}, s)
}

func formatCookies(data CookieData) string {
	parts := make([]string, 0, 6)
	seen := make(map[string]bool, 6)
	add := func(k, v string) {
		k = sanitizeCookieToken(k)
		v = sanitizeCookieToken(v)
		if k == "" || v == "" || seen[k] {
			return
		}
		seen[k] = true
		parts = append(parts, k+"="+v)
	}
	if data.UIN > 0 {
		o := "o" + strconv.FormatInt(data.UIN, 10)
		add("uin", o)
		add("p_uin", o)
	}
	add("skey", data.SKey)
	seen["skey"] = true
	add("p_skey", data.PSKey)
	seen["p_skey"] = true
	if len(data.Cookies) > 0 {
		extras := make([]string, 0, len(data.Cookies))
		for k := range data.Cookies {
			if !seen[k] {
				extras = append(extras, k)
			}
		}
		sort.Strings(extras)
		for _, k := range extras {
			add(k, data.Cookies[k])
		}
	}
	return strings.Join(parts, "; ")
}
