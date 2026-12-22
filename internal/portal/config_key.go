package portal

import (
	"encoding/base64"
	"encoding/hex"
)

// parseKey accepts 32-byte keys as hex, base64 or raw bytes.
func parseKey(raw string) ([]byte, bool) {
	if len(raw) == 32 {
		return []byte(raw), true
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
		return b, true
	}
	encodings := []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding}
	for _, enc := range encodings {
		if b, err := enc.DecodeString(raw); err == nil && len(b) == 32 {
			return b, true
		}
	}
	return nil, false
}
