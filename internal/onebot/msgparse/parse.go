package msgparse

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"obrt/internal/model"
)

const (
	maxMessageStringBytes = 4 << 20 // 4 MiB
	maxMessageSegments    = 4096
)

func ParseMessage(raw json.RawMessage, autoEscape bool) ([]model.Element, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil, fmt.Errorf("message is required")
	}
	switch s[0] {
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, fmt.Errorf("message: %w", err)
		}
		if len(text) > maxMessageStringBytes {
			return nil, fmt.Errorf("message string exceeds %d bytes", maxMessageStringBytes)
		}
		if autoEscape {
			return []model.Element{{Type: model.ElemText, Text: text}}, nil
		}
		if !strings.Contains(text, "[CQ:") {
			return []model.Element{{Type: model.ElemText, Text: UnescapeText(text)}}, nil
		}
		return fromCQ(text), nil
	case '{':
		var one rawSegment
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, fmt.Errorf("message segment: %w", err)
		}
		el, ok, err := fromSegment(one)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		return []model.Element{el}, nil
	case '[':
		var many []rawSegment
		if err := json.Unmarshal(raw, &many); err != nil {
			return nil, fmt.Errorf("message array: %w", err)
		}
		if len(many) > maxMessageSegments {
			return nil, fmt.Errorf("message array exceeds %d segments", maxMessageSegments)
		}
		out := make([]model.Element, 0, len(many))
		for _, seg := range many {
			el, ok, err := fromSegment(seg)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, el)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("message must be a string, object or array")
}

type rawSegment struct {
	Type string                     `json:"type"`
	Data map[string]json.RawMessage `json:"data"`
}

func strOf(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String()
	}
	return ""
}

func intOf(m map[string]json.RawMessage, key string) int64 {
	s := strings.TrimSpace(strOf(m, key))
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func fromSegment(seg rawSegment) (model.Element, bool, error) {
	t := strings.ToLower(strings.TrimSpace(seg.Type))
	if t == "" {
		return model.Element{}, false, fmt.Errorf("segment: missing type")
	}
	switch t {
	case "text":
		return model.Element{Type: model.ElemText, Text: strOf(seg.Data, "text")}, true, nil
	case "at":
		qq := strings.TrimSpace(strOf(seg.Data, "qq"))
		if strings.EqualFold(qq, "all") {
			return model.Element{Type: model.ElemAt, UIN: 0}, true, nil
		}
		v, err := strconv.ParseInt(qq, 10, 64)
		if err != nil {
			return model.Element{}, false, fmt.Errorf("at.qq: must be a number or \"all\"")
		}
		return model.Element{Type: model.ElemAt, UIN: v}, true, nil
	case "face":
		return model.Element{Type: model.ElemFace, FaceID: intOf(seg.Data, "id")}, true, nil
	case "reply":
		return model.Element{Type: model.ElemReply,
			ReplyMsgID: int32(intOf(seg.Data, "id"))}, true, nil
	case "image":
		return model.Element{Type: model.ElemImage,
			FileID: strOf(seg.Data, "file"), URL: strOf(seg.Data, "url"),
			Summary: strOf(seg.Data, "summary"), SubType: intOf(seg.Data, "sub_type")}, true, nil
	case "record":
		return model.Element{Type: model.ElemRecord,
			FileID: strOf(seg.Data, "file"), URL: strOf(seg.Data, "url")}, true, nil
	case "video":
		return model.Element{Type: model.ElemVideo,
			FileID: strOf(seg.Data, "file"), URL: strOf(seg.Data, "url"),
			Thumb: strOf(seg.Data, "thumb")}, true, nil
	case "file":
		return model.Element{Type: model.ElemFile,
			FileID: strOf(seg.Data, "file"), Name: strOf(seg.Data, "name"),
			Size: intOf(seg.Data, "file_size")}, true, nil
	case "forward":
		return model.Element{Type: model.ElemForward, FileID: strOf(seg.Data, "id")}, true, nil
	case "json":
		return model.Element{Type: model.ElemJSON, Text: strOf(seg.Data, "data")}, true, nil
	case "xml":
		return model.Element{Type: model.ElemXML, Text: strOf(seg.Data, "data")}, true, nil
	case "markdown":
		return model.Element{Type: model.ElemMarkdown, Text: strOf(seg.Data, "content")}, true, nil
	case "mface":
		return model.Element{Type: model.ElemMface, EmojiID: strOf(seg.Data, "emoji_id"),
			Summary: strOf(seg.Data, "summary")}, true, nil
	case "poke":
		return model.Element{Type: model.ElemPoke}, true, nil
	}
	return model.Element{}, false, nil
}

func fromCQ(text string) []model.Element {
	segs := ParseCQ(text)
	out := make([]model.Element, 0, len(segs))
	for _, seg := range segs {
		if seg.Type == "" || seg.Type == "text" {
			out = append(out, model.Element{Type: model.ElemText, Text: seg.Data["text"]})
			continue
		}
		rawData := make(map[string]json.RawMessage, len(seg.Data))
		for k, v := range seg.Data {
			rawData[k] = json.RawMessage(strconv.Quote(v))
		}
		el, ok, err := fromSegment(rawSegment{Type: seg.Type, Data: rawData})
		if err != nil || !ok {
			out = append(out, model.Element{Type: model.ElemText, Text: FormatCQSegment(seg)})
			continue
		}
		out = append(out, el)
	}
	return out
}
