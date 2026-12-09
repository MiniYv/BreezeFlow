package onebot

import (
	"encoding/json"
	"strconv"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/msgparse"
)

// LookupForward accepts runtime ids and the opaque resid emitted by forward segments.
func (e *Engine) LookupForward(reference string) (model.MessageRecord, bool) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return model.MessageRecord{}, false
	}
	if id, err := strconv.ParseInt(reference, 10, 32); err == nil {
		if rec, ok := e.lookupMessage(int32(id)); ok {
			if normalized, valid := normalizeForwardRecord(rec); valid {
				return normalized, true
			}
		}
	}
	index, ok := e.st.(interface {
		GetForward(string) (model.MessageRecord, error)
	})
	if !ok {
		return model.MessageRecord{}, false
	}
	rec, err := index.GetForward(reference)
	if err != nil {
		return model.MessageRecord{}, false
	}
	return normalizeForwardRecord(rec)
}

func normalizeForwardRecord(rec model.MessageRecord) (model.MessageRecord, bool) {
	var body map[string]json.RawMessage
	if json.Unmarshal(rec.Payload, &body) != nil {
		return model.MessageRecord{}, false
	}
	elements, err := msgparse.ParseMessage(body["message"], false)
	if err != nil {
		return model.MessageRecord{}, false
	}
	found := false
	for _, el := range elements {
		if el.Type == model.ElemForward && strings.TrimSpace(el.FileID) != "" {
			found = true
			break
		}
	}
	if !found {
		return model.MessageRecord{}, false
	}
	// Native forward readers consume segment arrays, including for legacy CQ records.
	if message := strings.TrimSpace(string(body["message"])); strings.HasPrefix(message, `"`) {
		body["message"], err = json.Marshal(msgparse.Segments(elements))
		if err != nil {
			return model.MessageRecord{}, false
		}
		rec.Payload, err = json.Marshal(body)
		if err != nil {
			return model.MessageRecord{}, false
		}
	}
	return rec, true
}
