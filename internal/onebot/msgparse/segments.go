package msgparse

// segments.go -- OneBot array projection for stored messages.
// Records persisted before the format switch hold a CQ string; get_msg must
// answer in array form regardless, or the consumer cannot parse a quote target.

import "obrt/internal/model"

// Segments converts neutral elements into OneBot array segments.
func Segments(els []model.Element) []map[string]any {
	out := make([]map[string]any, 0, len(els))
	for _, el := range els {
		var typ string
		data := map[string]any{}
		switch el.Type {
		case model.ElemText:
			typ, data = "text", map[string]any{"text": el.Text}
		case model.ElemAt:
			typ, data = "at", map[string]any{"qq": el.UIN}
		case model.ElemFace:
			typ, data = "face", map[string]any{"id": el.FaceID}
		case model.ElemImage:
			typ, data = "image", map[string]any{"file": el.FileID, "url": el.URL}
		case model.ElemRecord:
			typ, data = "record", map[string]any{"file": el.FileID, "url": el.URL}
		case model.ElemVideo:
			typ, data = "video", map[string]any{"file": el.FileID, "url": el.URL}
		case model.ElemFile:
			typ, data = "file", map[string]any{"file": el.FileID, "name": el.Name}
		case model.ElemReply:
			typ, data = "reply", map[string]any{"id": el.ReplyMsgID}
		default:
			continue
		}
		out = append(out, map[string]any{"type": typ, "data": data})
	}
	return out
}

// CQToSegments parses a CQ string into array segments. A string without any
// CQ code becomes one text segment, which is what a plain message always was.
func CQToSegments(s string) []map[string]any {
	return Segments(fromCQ(s))
}
