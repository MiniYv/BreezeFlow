package tests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// pttTextFake satisfies Deps via an embedded nil Deps, overrides Lookup, and
// records the transcription requests so a test asserts param dispatch.
type pttTextFake struct {
	actions.Deps
	records map[int32]model.MessageRecord
	got     []int64
	text    string
	err     error
}

func (f *pttTextFake) Lookup(id int32) (model.MessageRecord, bool) {
	rec, ok := f.records[id]
	return rec, ok
}

func (f *pttTextFake) PttText(_ context.Context, messageID int64) (string, error) {
	f.got = append(f.got, messageID)
	return f.text, f.err
}

func execPttText(t *testing.T, deps actions.Deps, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", k, err)
		}
		raw[k] = b
	}
	reg := actions.Build(deps)
	entry, ok := reg.Resolve("fetch_ptt_text")
	if !ok {
		t.Fatalf("action fetch_ptt_text not registered")
	}
	return reg.Execute(context.Background(), entry, raw)
}

func TestPttTextRegistered(t *testing.T) {
	if _, ok := actions.Build(nil).Resolve("fetch_ptt_text"); !ok {
		t.Fatal("fetch_ptt_text must be registered")
	}
}

func TestPttTextBadParams(t *testing.T) {
	cases := []struct {
		params map[string]any
		why    string
	}{
		{map[string]any{}, "missing message_id"},
		{map[string]any{"message_id": "abc"}, "message_id not a number"},
		{map[string]any{"message_id": 1 << 40}, "message_id out of int32 range"},
	}
	for _, c := range cases {
		res := execPttText(t, nil, c.params)
		if res.Retcode != model.RetBadRequest {
			t.Fatalf("%s: want 1400, got %+v", c.why, res)
		}
	}
}

func TestPttTextWithoutCapability(t *testing.T) {
	res := execPttText(t, nil, map[string]any{"message_id": 5})
	if res.Retcode != model.RetFailed {
		t.Fatalf("no capability must answer RetFailed: %+v", res)
	}
}

func TestPttTextCallHost(t *testing.T) {
	f := &pttTextFake{
		records: map[int32]model.MessageRecord{5: {MessageID: 5, ServerMsgID: "srv-5"}},
		text:    "hello text",
	}
	res := execPttText(t, f, map[string]any{"message_id": 5})
	if res.Retcode != model.RetOK {
		t.Fatalf("fetch_ptt_text: %+v", res)
	}
	if got := res.Data.(map[string]any)["text"]; got != "hello text" {
		t.Fatalf("text payload: %+v", got)
	}
	if len(f.got) != 1 || f.got[0] != 5 {
		t.Fatalf("host message id: %+v", f.got)
	}
}

func TestPttTextMissingMessage(t *testing.T) {
	f := &pttTextFake{records: map[int32]model.MessageRecord{}}
	res := execPttText(t, f, map[string]any{"message_id": 6})
	if res.Retcode != model.RetFailed {
		t.Fatalf("missing message must answer RetFailed: %+v", res)
	}
	if len(f.got) != 0 {
		t.Fatalf("missing message must not reach host: %+v", f.got)
	}
}

func TestPttTextHostError(t *testing.T) {
	f := &pttTextFake{
		records: map[int32]model.MessageRecord{5: {MessageID: 5}},
		err:     model.ErrHostTimeout,
	}
	res := execPttText(t, f, map[string]any{"message_id": 5})
	if res.Retcode != model.RetInternal {
		t.Fatalf("host timeout must map to 1200: %+v", res)
	}

	f.err = errors.New("boom")
	res = execPttText(t, f, map[string]any{"message_id": 5})
	if res.Retcode != model.RetFailed {
		t.Fatalf("generic host error must map to 100: %+v", res)
	}
}
