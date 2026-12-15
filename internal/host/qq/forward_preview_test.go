package qq

import "testing"

func TestForwardPreviewEmpty(t *testing.T) {
	if !(ForwardPreview{}).Empty() {
		t.Fatal("zero preview must be empty")
	}
	if (ForwardPreview{Summary: "s"}).Empty() {
		t.Fatal("summary-only preview must not be empty")
	}
	if (ForwardPreview{News: []string{"n"}}).Empty() {
		t.Fatal("news-only preview must not be empty")
	}
}

func TestBuildForwardARKOverrides(t *testing.T) {
	ark := buildForwardARK("resid-1", 2, []string{"alice", "bob"}, []string{"hi", "[图片]"}, ForwardPreview{
		Source: "custom source", Summary: "custom summary", Prompt: "[prompt]", News: []string{"line1", "line2"},
	})
	if ark["app"] != "com.tencent.multimsg" {
		t.Fatalf("app=%v", ark["app"])
	}
	if ark["desc"] != "[prompt]" || ark["prompt"] != "[prompt]" {
		t.Fatalf("prompt fields: %v %v", ark["desc"], ark["prompt"])
	}
	meta, _ := ark["meta"].(map[string]any)
	detail, _ := meta["detail"].(map[string]any)
	if detail["resid"] != "resid-1" || detail["source"] != "custom source" || detail["summary"] != "custom summary" {
		t.Fatalf("detail overrides not applied: %+v", detail)
	}
	news, _ := detail["news"].([]map[string]any)
	if len(news) != 2 || news[0]["text"] != "line1" || news[1]["text"] != "line2" {
		t.Fatalf("news=%+v", news)
	}
	extra, _ := ark["extra"].(map[string]any)
	if extra["tsum"] != 2 || extra["filename"] == "" || detail["uniseq"] != extra["filename"] {
		t.Fatalf("extra=%+v detail=%+v", extra, detail)
	}

	derived := buildForwardARK("resid-2", 2, []string{"alice", "bob"}, []string{"hi", "[图片]"}, ForwardPreview{})
	meta2, _ := derived["meta"].(map[string]any)
	detail2, _ := meta2["detail"].(map[string]any)
	if detail2["summary"] != "查看2条转发消息" || detail2["source"] != "聊天记录" {
		t.Fatalf("defaults missing: %+v", detail2)
	}
	news2, _ := detail2["news"].([]map[string]any)
	if len(news2) != 2 || news2[0]["text"] != "alice: hi" {
		t.Fatalf("derived news=%+v", news2)
	}
}

func TestParseSendLongMsgResid(t *testing.T) {
	result := fpbStr(3, "long-resid-7")
	resp := fpbBytes(2, result)
	got, _ := parseSendLongMsgResid(resp)
	if got != "long-resid-7" {
		t.Fatalf("resid=%q", got)
	}
	if got, _ := parseSendLongMsgResid([]byte("garbage")); got != "" {
		t.Fatalf("garbage must not yield a resid: %q", got)
	}
}

func TestBuildLongMsgBodyTextNode(t *testing.T) {
	node := longMsgNode{
		UserID: 10001, Nickname: "alice", Time: 1700000000,
		Elements: []map[string]any{
			{"textElement": map[string]any{"content": "hello"}},
			{"faceElement": map[string]any{"faceIndex": float64(14), "faceType": float64(1)}},
		},
	}
	body, err := buildLongMsgBody(node, false, "u_self")
	if err != nil {
		t.Fatal(err)
	}
	if len(body) == 0 {
		t.Fatal("empty node body")
	}
	empty := longMsgNode{UserID: 1, Elements: []map[string]any{{"unknownElement": map[string]any{}}, {"picElement": nil}}}
	if _, err := buildLongMsgBody(empty, false, "u_self"); err == nil {
		t.Fatal("unencodable node must fail instead of disappearing")
	}
}
