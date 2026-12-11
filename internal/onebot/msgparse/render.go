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
			// An unresolved reply (id 0) must not emit reply,id=0: a consumer
			// then calls get_msg with 0 and fails. Fall back to its text.
			if el.ReplyMsgID == 0 {
				if el.Text != "" {
					b.WriteString("[CQ:text,text=")
					b.WriteString(EscapeText(el.Text))
					b.WriteString("]")
				}
				break
			}
			b.WriteString(fmt.Sprintf("[CQ:reply,id=%d]", el.ReplyMsgID))
			if el.Text != "" {
				b.WriteString("[CQ:text,text=")
				b.WriteString(EscapeText(el.Text))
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
				EscapeText(el.FileID), EscapeText(el.Name)))
		case model.ElemForward:
			b.WriteString(fmt.Sprintf("[CQ:forward,id=%s]", EscapeText(el.FileID)))
		case model.ElemJSON:
			b.WriteString(fmt.Sprintf("[CQ:json,data=%s]", EscapeText(el.Text)))
		case model.ElemXML:
			b.WriteString(fmt.Sprintf("[CQ:xml,data=%s]", EscapeText(el.Text)))
		case model.ElemMarkdown:
			b.WriteString(fmt.Sprintf("[CQ:markdown,content=%s]", EscapeText(el.Text)))
		case model.ElemMface:
			b.WriteString(fmt.Sprintf("[CQ:mface,emoji_id=%s]", EscapeText(el.EmojiID)))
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
	fmt.Fprintf(b, "[CQ:%s,file=%s]", kind, EscapeText(file))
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
		if el.ReplyMsgID == 0 {
			// Unresolved reply falls back to plain text: emitting id=0 would
			// make a consumer call get_msg with 0 and fail.
			if el.Text == "" {
				return nil, false
			}
			typ = "text"
			data["text"] = el.Text
		} else {
			typ = "reply"
			data["id"] = fmt.Sprintf("%d", el.ReplyMsgID)
			if el.Text != "" {
				data["text"] = el.Text
			}
		}
	case model.ElemImage:
		typ = "image"
		// Prefer the served http URL: it stays valid as the cache rotates and
		// AstrBot reads it only when it needs the pixels.
		data["file"] = firstNonEmpty(el.URL, el.FileID)
		data["url"] = el.URL
		if el.Summary != "" {
			data["summary"] = el.Summary
		}
		if el.SubType != 0 {
			data["sub_type"] = fmt.Sprintf("%d", el.SubType)
		}
	case model.ElemRecord:
		typ = "record"
		data["file"] = firstNonEmpty(el.FileID, el.URL)
		data["url"] = el.URL
		if el.MD5 != "" {
			data["md5"] = el.MD5
		}
		if el.Size != 0 {
			data["size"] = el.Size
		}
		if el.Duration != 0 {
			data["duration"] = el.Duration
		}
		if el.Format != 0 {
			data["format"] = el.Format
		}
		if el.UUID != "" {
			data["uuid"] = el.UUID
		}
		if el.PttFileID != 0 {
			data["file_id"] = el.PttFileID
		}
	case model.ElemVideo:
		typ = "video"
		data["file"] = firstNonEmpty(el.FileID, el.URL)
		data["url"] = el.URL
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
