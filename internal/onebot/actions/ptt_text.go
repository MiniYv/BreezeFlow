package actions

// ptt_text.go — voice-to-text transcription for a received voice message.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// pttTextDeps is the optional host capability behind fetch_ptt_text. A source
// without it keeps the action registered but answers "not supported".
type pttTextDeps interface {
	// PttText asks QQ to transcribe one voice message and returns the text.
	PttText(ctx context.Context, messageID int64) (string, error)
}

// pttTextUnsupported is the wording used when the host lacks the capability.
const pttTextUnsupported = "当前消息源不支持语音转文字"

func pttTextActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "fetch_ptt_text", Category: "消息",
				Summary: "语音转文字，返回转写文本",
				Params: []ParamDoc{
					{Name: "message_id", Type: "integer", Required: true, Desc: "语音消息 ID"},
				},
				Returns: "{ text }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				id, _ := b.Int("message_id", actionkit.AllowNegative())
				if !b.Has("message_id") {
					b.Required("message_id")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				// Runtime message ids are signed 32-bit; reject anything wider
				// before it is narrowed into Lookup.
				if id != int64(int32(id)) {
					return model.Fail(model.RetBadRequest, "message_id must be a signed 32-bit runtime message ID")
				}
				pt, ok := deps.(pttTextDeps)
				if !ok {
					return model.Fail(model.RetFailed, pttTextUnsupported)
				}
				if _, ok := deps.Lookup(int32(id)); !ok {
					return model.Fail(model.RetFailed, "message not found: %d", int32(id))
				}
				text, err := pt.PttText(ctx, id)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(map[string]any{"text": text})
			},
		},
	}
}
