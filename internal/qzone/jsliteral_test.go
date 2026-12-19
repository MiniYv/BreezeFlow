package qzone

import "testing"

func TestParseJsLiteralObject(t *testing.T) {
	src := []byte(`{main:{hasMoreFeeds:true, begintime:'1796921523', pagenum:'2'}, data:[{appid:'311', key:'abc', abstime:'1797543414', nickname:'小熊[em]e328059[\/em]'}, undefined]}`)
	v, err := parseJsLiteral(src)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T", v)
	}
	main, ok := m["main"].(map[string]any)
	if !ok {
		t.Fatalf("main not map: %T", m["main"])
	}
	if main["hasMoreFeeds"] != true {
		t.Fatalf("hasMoreFeeds=%v", main["hasMoreFeeds"])
	}
	if main["begintime"] != "1796921523" {
		t.Fatalf("begintime=%v", main["begintime"])
	}
	data, ok := m["data"].([]any)
	if !ok || len(data) != 1 {
		t.Fatalf("data=%v (want 1 item, undefined hole dropped)", m["data"])
	}
	item := data[0].(map[string]any)
	if item["appid"] != "311" || item["key"] != "abc" || item["abstime"] != "1797543414" {
		t.Fatalf("item=%v", item)
	}
	// \/ should decode to /
	if item["nickname"] != "小熊[em]e328059[/em]" {
		t.Fatalf("nickname=%q", item["nickname"])
	}
}

func TestParseJsLiteralEscapes(t *testing.T) {
	// \x3C -> '<', \x22 -> '"', \u4E2D -> '中'
	src := []byte(`{s:'\x3Cli class=\x22f-single\x22>\u4E2D\u6587<\/li>', n:123, f:1.5, b:true, z:null, u:undefined}`)
	v, err := parseJsLiteral(src)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	m := v.(map[string]any)
	want := `<li class="f-single">中文</li>`
	if m["s"] != want {
		t.Fatalf("s=%q want %q", m["s"], want)
	}
	if m["n"] != float64(123) || m["f"] != float64(1.5) {
		t.Fatalf("numbers=%v %v", m["n"], m["f"])
	}
	if m["b"] != true || m["z"] != nil || m["u"] != nil {
		t.Fatalf("b/z/u=%v/%v/%v", m["b"], m["z"], m["u"])
	}
}

func TestParseJsLiteralProtoPollutionBlocked(t *testing.T) {
	src := []byte(`{__proto__:{polluted:1}, safe:'ok'}`)
	v, err := parseJsLiteral(src)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	m := v.(map[string]any)
	if _, exists := m["__proto__"]; exists {
		t.Fatalf("__proto__ must be dropped")
	}
	if m["safe"] != "ok" {
		t.Fatalf("safe=%v", m["safe"])
	}
}

func TestParseJsLiteralNestedArrays(t *testing.T) {
	src := []byte(`{a:[1,2,3,],b:{c:[{d:'x'},]}}`)
	v, err := parseJsLiteral(src)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	m := v.(map[string]any)
	a := m["a"].([]any)
	if len(a) != 3 || a[2] != float64(3) {
		t.Fatalf("a=%v", a)
	}
	b := m["b"].(map[string]any)
	c := b["c"].([]any)
	if len(c) != 1 || c[0].(map[string]any)["d"] != "x" {
		t.Fatalf("b.c=%v", b["c"])
	}
}

func TestParseJsLiteralDoubleQuotedKeys(t *testing.T) {
	// Standard JSON must also parse (JSON is a JS-literal subset).
	src := []byte(`{"code":0,"message":"ok","data":{"x":1}}`)
	v, err := parseJsLiteral(src)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	m := v.(map[string]any)
	if m["code"] != float64(0) || m["message"] != "ok" {
		t.Fatalf("m=%v", m)
	}
	if m["data"].(map[string]any)["x"] != float64(1) {
		t.Fatalf("data=%v", m["data"])
	}
}
