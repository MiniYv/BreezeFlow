package actions

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"obrt/internal/model"
)

type forwardLookupDeps struct {
	fakeDeps
	references map[string]model.MessageRecord
	rows       []map[string]any
	fetchErr   error
	fetched    []model.MessageRecord
	urls       map[string]string
}

func (f *forwardLookupDeps) LookupForward(reference string) (model.MessageRecord, bool) {
	rec, ok := f.references[reference]
	return rec, ok
}

func (f *forwardLookupDeps) FetchForward(_ context.Context, rec model.MessageRecord) ([]map[string]any, error) {
	f.fetched = append(f.fetched, rec)
	return f.rows, f.fetchErr
}

func (f *forwardLookupDeps) MediaURL(path string) (string, bool) {
	url, ok := f.urls[path]
	return url, ok
}

func storedForward(id int32, cq bool) model.MessageRecord {
	var message any = []any{map[string]any{"type": "forward", "data": map[string]any{"id": "opaque-resid"}}}
	if cq {
		message = "[CQ:forward,id=opaque-resid]"
	}
	payload, _ := json.Marshal(map[string]any{"message": message})
	return model.MessageRecord{MessageID: id, GroupID: 30001, ServerMsgID: "7717251274075718694", Payload: payload}
}

func textForwardNodes() []map[string]any {
	return []map[string]any{{"type": "node", "data": map[string]any{"user_id": 10002, "nickname": "sender", "content": []any{
		map[string]any{"type": "text", "data": map[string]any{"text": "actual body"}},
	}}}}
}

func TestGetForwardAcceptsRuntimeAndSegmentReferences(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params map[string]any
		cq     bool
	}{
		{"runtime", map[string]any{"message_id": -42}, false},
		{"runtime-string", map[string]any{"message_id": "-42"}, false},
		{"segment-id", map[string]any{"id": "opaque-resid"}, false},
		{"resid-alias", map[string]any{"resid": "opaque-resid"}, false},
		{"legacy-cq", map[string]any{"id": "opaque-resid"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := storedForward(-42, tc.cq)
			deps := &forwardLookupDeps{fakeDeps: fakeDeps{online: true, records: map[int32]model.MessageRecord{-42: rec}},
				references: map[string]model.MessageRecord{"opaque-resid": rec}, rows: textForwardNodes()}
			res := call(t, newRegistry(deps), "get_forward_msg", tc.params)
			if res.Failed() || len(deps.fetched) != 1 || deps.fetched[0].ServerMsgID != rec.ServerMsgID || deps.fetched[0].GroupID != rec.GroupID {
				t.Fatalf("reference not resolved to original source: %+v fetched=%+v", res, deps.fetched)
			}
			var normalized struct {
				Message []map[string]any `json:"message"`
			}
			if err := json.Unmarshal(deps.fetched[0].Payload, &normalized); err != nil || len(normalized.Message) != 1 {
				t.Fatalf("native fetch did not receive segment-array payload: %s %v", deps.fetched[0].Payload, err)
			}
		})
	}
}

func TestGetForwardRejectsInvalidReferencesAndEmptyNodes(t *testing.T) {
	rec := storedForward(5, false)
	deps := &forwardLookupDeps{fakeDeps: fakeDeps{online: true, records: map[int32]model.MessageRecord{5: rec}},
		references: map[string]model.MessageRecord{"opaque-resid": rec}, rows: textForwardNodes()}
	registry := newRegistry(deps)
	for _, params := range []map[string]any{
		{}, {"id": ""}, {"id": 5}, {"message_id": 0}, {"message_id": 4294967301},
		{"message_id": -2147483649}, {"message_id": 7717251274075718694},
		{"id": "opaque-resid", "message_id": 5},
	} {
		res := call(t, registry, "get_forward_msg", params)
		if res.Retcode != model.RetBadRequest {
			t.Fatalf("invalid reference was accepted or truncated: %+v => %+v", params, res)
		}
	}
	if len(deps.fetched) != 0 {
		t.Fatal("invalid references must not fetch native content")
	}
	for _, params := range []map[string]any{{"id": "unknown"}, {"id": "4294967301"}} {
		if res := call(t, registry, "get_forward_msg", params); res.Retcode != model.RetFailed {
			t.Fatalf("unknown reference should fail: %+v", res)
		}
	}
	for _, rows := range [][]map[string]any{
		nil, {}, {nil}, {{"type": "node", "data": map[string]any{"content": []any{}}}},
		{{"type": "node", "data": map[string]any{"content": ""}}},
	} {
		deps.rows = rows
		if res := call(t, registry, "get_forward_msg", map[string]any{"id": "opaque-resid"}); res.Retcode != model.RetFailed {
			t.Fatalf("empty nodes were reported as success: %+v => %+v", rows, res)
		}
	}
	deps.rows, deps.fetchErr = textForwardNodes(), errors.New("native fetch failed")
	if res := call(t, registry, "get_forward_msg", map[string]any{"message_id": 5}); res.Retcode != model.RetFailed {
		t.Fatalf("native failure was reported as success: %+v", res)
	}
}

func TestGetForwardAddsServableMediaURLsWithoutReplacingFiles(t *testing.T) {
	rec := storedForward(5, false)
	var content []any
	urls := make(map[string]string)
	for _, typ := range []string{"image", "record", "video", "file"} {
		path := "E:/media/" + typ
		urls[path] = "http://media.test/" + typ
		content = append(content, map[string]any{"type": typ, "data": map[string]any{"file": path}})
	}
	content = append(content,
		map[string]any{"type": "video", "data": map[string]any{"file": "E:/media/video", "url": "https://existing.test/video"}},
		map[string]any{"type": "image", "data": map[string]any{"file": "E:/not-served.png"}})
	deps := &forwardLookupDeps{fakeDeps: fakeDeps{online: true}, references: map[string]model.MessageRecord{"opaque-resid": rec},
		rows: []map[string]any{{"type": "node", "data": map[string]any{"content": content}}}, urls: urls}
	res := call(t, newRegistry(deps), "get_forward_msg", map[string]any{"id": "opaque-resid"})
	if res.Failed() {
		t.Fatalf("media forward fetch failed: %+v", res)
	}
	for i, typ := range []string{"image", "record", "video", "file"} {
		data := content[i].(map[string]any)["data"].(map[string]any)
		if data["file"] != "E:/media/"+typ || data["url"] != urls["E:/media/"+typ] {
			t.Fatalf("media file changed or URL missing: %+v", data)
		}
	}
	if data := content[4].(map[string]any)["data"].(map[string]any); data["url"] != "https://existing.test/video" {
		t.Fatalf("existing remote URL overwritten: %+v", data)
	}
	if data := content[5].(map[string]any)["data"].(map[string]any); data["url"] != nil {
		t.Fatalf("unservable media received a fabricated URL: %+v", data)
	}
}
