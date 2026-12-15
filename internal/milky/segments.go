package milky

import (
	"fmt"
	"strconv"
	"strings"

	"obrt/internal/model"
)

// ToModelElements converts Milky outgoing segments into BreezeFlow domain elements.
func ToModelElements(segs []Segment) []model.Element {
	out := make([]model.Element, 0, len(segs))
	for _, s := range segs {
		d := s.Data
		if d == nil {
			d = map[string]any{}
		}
		switch s.Type {
		case "text":
			txt := asString(d["text"])
			if txt != "" {
				out = append(out, model.Element{Type: model.ElemText, Text: txt})
			}
		case "mention", "at":
			rawID := d["user_id"]
			if rawID == nil {
				rawID = d["qq"]
			}
			if strings.EqualFold(asString(rawID), "all") {
				out = append(out, model.Element{Type: model.ElemAt, UIN: 0, Summary: "@全体成员"})
			} else if uin := asInt64(rawID); uin > 0 {
				out = append(out, model.Element{
					Type:    model.ElemAt,
					UIN:     uin,
					Summary: fmt.Sprintf("@%d", uin),
				})
			}
		case "mention_all":
			out = append(out, model.Element{Type: model.ElemAt, UIN: 0, Summary: "@全体成员"})
		case "face":
			fid := asInt64(d["face_id"])
			if fid == 0 {
				fid = asInt64(d["id"])
			}
			out = append(out, model.Element{Type: model.ElemFace, FaceID: fid})
		case "reply":
			seq := asInt64(d["message_seq"])
			if seq == 0 {
				seq = asInt64(d["id"])
			}
			out = append(out, model.Element{Type: model.ElemReply, ReplySeq: seq})
		case "image":
			uri := firstString(d, "uri", "url", "file")
			out = append(out, model.Element{
				Type:    model.ElemImage,
				URL:     uri,
				FileID:  uri,
				Summary: asString(d["summary"]),
			})
		case "record":
			uri := firstString(d, "uri", "url", "file")
			out = append(out, model.Element{
				Type:   model.ElemRecord,
				URL:    uri,
				FileID: uri,
			})
		case "video":
			uri := firstString(d, "uri", "url", "file")
			out = append(out, model.Element{
				Type:   model.ElemVideo,
				URL:    uri,
				FileID: uri,
				Thumb:  asString(d["thumb_uri"]),
			})
		case "file":
			uri := firstString(d, "uri", "url", "file")
			out = append(out, model.Element{
				Type:   model.ElemFile,
				URL:    uri,
				FileID: uri,
				Name:   asString(d["file_name"]),
			})
		case "light_app", "json":
			payload := firstString(d, "json_payload", "data")
			if payload != "" {
				out = append(out, model.Element{Type: model.ElemJSON, Text: payload})
			}
		case "xml":
			payload := firstString(d, "xml_payload", "data")
			if payload != "" {
				out = append(out, model.Element{Type: model.ElemXML, Text: payload})
			}
		case "markdown":
			if content := firstString(d, "content", "text"); content != "" {
				out = append(out, model.Element{Type: model.ElemMarkdown, Text: content})
			}
		case "forward":
			out = append(out, model.Element{
				Type:   model.ElemForward,
				FileID: firstString(d, "forward_id", "id"),
			})
		}
	}
	return out
}

// FromModelElements converts BreezeFlow domain elements into Milky incoming segments.
func FromModelElements(els []model.Element) []Segment {
	out := make([]Segment, 0, len(els))
	for _, el := range els {
		switch el.Type {
		case model.ElemText:
			out = append(out, Segment{
				Type: "text",
				Data: map[string]any{"text": el.Text},
			})
		case model.ElemAt:
			if el.UIN == 0 {
				out = append(out, Segment{
					Type: "mention_all",
					Data: map[string]any{},
				})
			} else {
				out = append(out, Segment{
					Type: "mention",
					Data: map[string]any{"user_id": el.UIN},
				})
			}
		case model.ElemFace:
			out = append(out, Segment{
				Type: "face",
				Data: map[string]any{"face_id": strconv.FormatInt(el.FaceID, 10)},
			})
		case model.ElemReply:
			seq := el.ReplySeq
			if seq == 0 {
				seq = int64(el.ReplyMsgID)
			}
			out = append(out, Segment{
				Type: "reply",
				Data: map[string]any{"message_seq": seq},
			})
		case model.ElemImage:
			uri := el.URL
			if uri == "" {
				uri = el.FileID
			}
			subType := "normal"
			if el.SubType == 1 {
				subType = "sticker"
			}
			out = append(out, Segment{
				Type: "image",
				Data: map[string]any{
					"resource_id": el.FileID,
					"temp_url":    uri,
					"uri":         uri,
					"width":       el.Width,
					"height":      el.Height,
					"summary":     el.Summary,
					"sub_type":    subType,
				},
			})
		case model.ElemRecord:
			uri := el.URL
			if uri == "" {
				uri = el.FileID
			}
			out = append(out, Segment{
				Type: "record",
				Data: map[string]any{
					"resource_id": el.FileID,
					"temp_url":    uri,
					"uri":         uri,
					"duration":    el.Duration,
				},
			})
		case model.ElemVideo:
			uri := el.URL
			if uri == "" {
				uri = el.FileID
			}
			out = append(out, Segment{
				Type: "video",
				Data: map[string]any{
					"resource_id": el.FileID,
					"temp_url":    uri,
					"uri":         uri,
					"width":       el.Width,
					"height":      el.Height,
					"duration":    el.Duration,
				},
			})
		case model.ElemFile:
			out = append(out, Segment{
				Type: "file",
				Data: map[string]any{
					"file_id":   el.FileID,
					"file_name": el.Name,
					"file_size": el.Size,
				},
			})
		case model.ElemMface:
			out = append(out, Segment{
				Type: "market_face",
				Data: map[string]any{
					"summary":   el.Summary,
					"face_id":   el.EmojiID,
					"face_name": el.Summary,
				},
			})
		case model.ElemForward:
			out = append(out, Segment{
				Type: "forward",
				Data: map[string]any{"forward_id": el.FileID},
			})
		case model.ElemJSON:
			out = append(out, Segment{
				Type: "light_app",
				Data: map[string]any{"json_payload": el.Text},
			})
		case model.ElemXML:
			out = append(out, Segment{
				Type: "xml",
				Data: map[string]any{"xml_payload": el.Text},
			})
		case model.ElemMarkdown:
			out = append(out, Segment{
				Type: "text",
				Data: map[string]any{"text": el.Text},
			})
		}
	}
	return out
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := asString(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	default:
		return fmt.Sprint(x)
	}
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	default:
		return 0
	}
}
