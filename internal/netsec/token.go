package netsec

import (
	"crypto/sha256"
	"crypto/subtle"
)

// ConstantTimeTokenEqual compares two secrets without leaking length or prefix
// timing information through early-exit byte comparisons.
func ConstantTimeTokenEqual(provided, expected string) bool {
	h1 := sha256.Sum256([]byte(provided))
	h2 := sha256.Sum256([]byte(expected))
	hashEq := subtle.ConstantTimeCompare(h1[:], h2[:]) == 1
	return hashEq && len(provided) == len(expected)
}

// VerifyAccessToken validates a caller-supplied access token against expected.
// When expected is empty, authentication is treated as disabled and true is
// returned; otherwise an empty provided token is rejected and comparison uses
// ConstantTimeTokenEqual.
func VerifyAccessToken(provided, expected string) bool {
	if expected == "" {
		return true
	}
	if provided == "" {
		return false
	}
	return ConstantTimeTokenEqual(provided, expected)
}
