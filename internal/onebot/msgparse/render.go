package msgparse

import (
	"fmt"
	"strings"

	"obrt/internal/model"
)

func RenderCQ(elems []model.Element) string {
	var b strings.Builder
	for _, el := range elems {
		switch el.Type {
		case model.ElemText:
			b.WriteString(EscapeText(el.Text))
		case model.ElemAt:
			if el.UIN == 0 {
				b.WriteString("[CQ:at,qq=all]")
			} else {
				b.WriteString(fmt.Sprintf("[CQ:at,qq=%d]", el.UIN))
			}
		case model.ElemFace:
			b.WriteString(fmt.Sprintf("[CQ:face,id=%d]", el.FaceID))
		case model.ElemReply:
			b.WriteString(fmt.Sprintf("[CQ:reply,id=%d]", el.ReplyMsgID))
			if el.ReplyMsgID == 0 && el.Text != "" {
				b.WriteString("[CQ:text,text=")
				b.WriteString(EscapeValue(el.Text))
				b.WriteString("]")
			}
		case model.ElemImage:
			writeFileSeg(&b, "image", el)
		case model.ElemRecord:
			writeFileSeg(&b, "record", el)
		case model.ElemVideo:
			writeFileSeg(&b, "video", el)
		case model.ElemFile:
			b.WriteString(fmt.Sprintf("[CQ:file,file=%s,name=%s]",
				EscapeValue(el.FileID), EscapeValue(el.Name)))
		case model.ElemForward:
			b.WriteString(fmt.Sprintf("[CQ:forward,id=%s]", EscapeValue(el.FileID)))
		case model.ElemJSON:
			b.WriteString(fmt.Sprintf("[CQ:json,data=%s]", EscapeValue(el.Text)))
		case model.ElemXML:
			b.WriteString(fmt.Sprintf("[CQ:xml,data=%s]", EscapeValue(el.Text)))
		case model.ElemMarkdown:
			b.WriteString(fmt.Sprintf("[CQ:markdown,content=%s]", EscapeValue(el.Text)))
		case model.ElemMface:
			b.WriteString(fmt.Sprintf("[CQ:mface,emoji_id=%s]", EscapeValue(el.EmojiID)))
		case model.ElemPoke:
			b.WriteString("[CQ:poke]")
		}
	}
	return b.String()
}

func writeFileSeg(b *strings.Builder, kind string, el model.Element) {
	file := el.FileID
	if file == "" {
		file = el.URL
	}
	if file == "" {
		file = el.Name
	}
	fmt.Fprintf(b, "[CQ:%s,file=%s]", kind, EscapeValue(file))
}

func ToSegments(elems []model.Element) []map[string]any {
	out := make([]map[string]any, 0, len(elems))
	for _, el := range elems {
		seg, ok := toSegment(el)
		if !ok {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func toSegment(el model.Element) (map[string]any, bool) {
	data := map[string]any{}
	var typ string
	switch el.Type {
	case model.ElemText:
		typ = "text"
		data["text"] = el.Text
	case model.ElemAt:
		typ = "at"
		if el.UIN == 0 {
			data["qq"] = "all"
		} else {
			data["qq"] = fmt.Sprintf("%d", el.UIN)
		}
	case model.ElemFace:
		typ = "face"
		data["id"] = fmt.Sprintf("%d", el.FaceID)
	case model.ElemReply:
		// An unresolved reply keeps its summary text so consumers still show
		// the quote instead of failing on an unqueryable id.
		typ = "reply"
		data["id"] = fmt.Sprintf("%d", el.ReplyMsgID)
		if el.ReplyMsgID == 0 && el.Text != "" {
			data["text"] = el.Text
		}
	case model.ElemImage:
		typ = "image"
		// Prefer the served http URL: it stays valid as the cache rotates and
		// AstrBot reads it only when it needs the pixels.
		data["file"] = firstNonEmpty(el.URL, el.FileID)
		if el.URL != "" {
			data["url"] = el.URL
		}
		if el.Summary != "" {
			data["summary"] = el.Summary
		}
		if el.SubType != 0 {
			data["sub_type"] = fmt.Sprintf("%d", el.SubType)
		}
	case model.ElemRecord:
		typ = "record"
		data["file"] = firstNonEmpty(el.FileID, el.URL)
		if el.URL != "" {
			data["url"] = el.URL
		}
	case model.ElemVideo:
		typ = "video"
		data["file"] = firstNonEmpty(el.FileID, el.URL)
		if el.URL != "" {
			data["url"] = el.URL
		}
	case model.ElemFile:
		typ = "file"
		data["file"] = firstNonEmpty(el.FileID, el.URL)
		if el.Name != "" {
			data["name"] = el.Name
			data["file_name"] = el.Name
		}
		if el.Size > 0 {
			data["file_size"] = fmt.Sprintf("%d", el.Size)
		}
		// A file segment carries no body: a consumer resolves it over http, and
		// it identifies the request with file_id. Both are required by the two
		// conventions in the wild, so both are always set.
		if el.URL != "" {
			data["url"] = el.URL
		}
		data["file_id"] = firstNonEmpty(el.FileID, el.URL, el.Name)
	case model.ElemForward:
		typ = "forward"
		data["id"] = el.FileID
	case model.ElemJSON:
		typ = "json"
		data["data"] = el.Text
	case model.ElemXML:
		typ = "xml"
		data["data"] = el.Text
	case model.ElemMarkdown:
		typ = "markdown"
		data["data"] = map[string]any{"content": el.Text}
	case model.ElemMface:
		typ = "mface"
		data["emoji_id"] = el.EmojiID
		if el.Summary != "" {
			data["summary"] = el.Summary
		}
	case model.ElemPoke:
		typ = "poke"
		data["id"] = ""
	default:
		return nil, false
	}
	return map[string]any{"type": typ, "data": data}, true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
