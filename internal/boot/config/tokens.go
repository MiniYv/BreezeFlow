package config

import (
	"crypto/rand"
	"encoding/base64"
)

// NewToken returns a high-entropy URL-safe secret. The unpadded base64 form is
// 43 chars, so legacy hex-ciphertext detection never mistakes it for a sealed
// token in mcpToken.
func NewToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// Without secure randomness, never emit an empty or predictable secret.
		panic("config: token generation failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}
