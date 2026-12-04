package protocol

import (
	"strings"

	"obrt/internal/model"
)

func ElementsFromRaw(raws []rawElement) ([]model.Element, int) {
	out := make([]model.Element, 0, len(raws))
	skipped := 0
	for _, r := range raws {
		el, ok := elementFromRaw(r)
		if !ok {
			skipped++
			continue
		}
		out = append(out, el)
	}
	return out, skipped
}

func elementFromRaw(r rawElement) (model.Element, bool) {
	t := strings.ToLower(strings.TrimSpace(r.Type))
	typ, ok := model.ElementTypeOf(t)
	if !ok {
		return model.Element{}, false
	}
	el := model.Element{Type: typ}
	switch typ {
	case model.ElemText:
		el.Text = r.Text
	case model.ElemAt:
		el.UIN = r.UIN.Int64()
		el.Summary = r.AtName
	case model.ElemFace:
		el.FaceID = r.FaceID.Int64()
	case model.ElemReply:
		el.ReplySeq = r.Seq.Int64()
		el.ReplyMsgID = int32(r.MessageID.Int64())
		el.ReplySender = r.Sender.Int64()
	case model.ElemImage:
		el.URL = r.URL
		el.FileID = r.FileID
		el.Name = r.FileName
		el.Summary = r.Summary
		el.Size = r.Size.Int64()
		el.Width = r.Width.Int64()
		el.Height = r.Height.Int64()
		el.SubType = r.SubType.Int64()
	case model.ElemRecord:
		el.URL = r.URL
		el.FileID = r.FileID
		el.Name = r.FileName
		el.Size = r.Size.Int64()
		el.Duration = r.Duration.Int64()
	case model.ElemVideo:
		el.URL = r.URL
		el.FileID = r.FileID
		el.Name = r.FileName
		el.Size = r.Size.Int64()
		el.Duration = r.Duration.Int64()
		el.Summary = r.ThumbURL
	case model.ElemFile:
		el.FileID = r.FileID
		el.Name = r.FileName
		el.Size = r.Size.Int64()
		el.URL = r.URL
	case model.ElemForward:
		el.FileID = r.FileID
		el.Name = r.Title
		el.Summary = r.Summary
		el.Text = r.Prompt
	case model.ElemJSON, model.ElemXML, model.ElemMarkdown:
		el.Text = r.Text
	case model.ElemMface:
		el.EmojiID = r.EmojiID
		el.Summary = r.AtName
	case model.ElemPoke:
		el.SubType = r.SubType.Int64()
	default:
		return model.Element{}, false
	}
	return el, true
}
