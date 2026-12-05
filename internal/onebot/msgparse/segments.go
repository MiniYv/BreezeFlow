package msgparse

// segments.go -- OneBot array projection for stored messages.
// Records persisted before the format switch hold a CQ string; get_msg must
// answer in array form regardless, or the consumer cannot parse a quote target.

import "obrt/internal/model"

// Segments converts neutral elements into the complete OneBot array shape.
// Keep this path identical to live-event projection so legacy CQ records do not
// lose extended segments during get_msg/history conversion.
func Segments(els []model.Element) []map[string]any { return ToSegments(els) }

// CQToSegments parses a CQ string into array segments. A string without any
// CQ code becomes one text segment, which is what a plain message always was.
func CQToSegments(s string) []map[string]any {
	return Segments(fromCQ(s))
}
