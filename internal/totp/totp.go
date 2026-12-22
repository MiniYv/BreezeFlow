// Package totp implements RFC 6238 time-based one-time passwords and the
// matching recovery codes for the panel login.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
)

const (
	// stepSeconds is the RFC 6238 default time step.
	stepSeconds = 30
	secretBytes = 20
	// recoveryAlphabet drops the easily confused 0/O/1/I characters.
	recoveryAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateSecret returns a fresh 20-byte key as unpadded uppercase base32.
func GenerateSecret() (string, error) {
	buf := make([]byte, secretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return b32.EncodeToString(buf), nil
}

// decodeSecret accepts padded or unpadded base32 in any case, ignoring spaces.
func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.TrimRight(s, "=")
	if s == "" {
		return nil, errors.New("totp: empty secret")
	}
	key, err := b32.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("totp: decode secret: %w", err)
	}
	return key, nil
}

// Code computes the 6-digit code for the given instant.
func Code(secret string, t time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	counter := uint64(t.Unix() / stepSeconds)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := uint32(sum[offset]&0x7f)<<24 |
		uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", value%1000000), nil
}

// Verify accepts the code when it matches any step within +/- skewSteps.
func Verify(secret, code string, t time.Time, skewSteps int) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	if skewSteps < 0 {
		skewSteps = 0
	}
	for i := -skewSteps; i <= skewSteps; i++ {
		candidate, err := Code(secret, t.Add(time.Duration(i*stepSeconds)*time.Second))
		if err != nil {
			return false
		}
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(code)) == 1 {
			return true
		}
	}
	return false
}

// OtpauthURL builds the provisioning URI an authenticator app scans.
func OtpauthURL(secret, issuer, account string) string {
	label := url.PathEscape(issuer + ":" + account)
	return "otpauth://totp/" + label +
		"?secret=" + url.QueryEscape(secret) +
		"&issuer=" + url.QueryEscape(issuer) +
		"&algorithm=SHA1&digits=6&period=30"
}

// RecoveryCodes returns n plaintext codes shaped XXXX-XXXX.
func RecoveryCodes(n int) ([]string, error) {
	if n < 0 {
		return nil, errors.New("totp: negative recovery code count")
	}
	out := make([]string, 0, n)
	seen := make(map[string]bool, n)
	limit := big.NewInt(int64(len(recoveryAlphabet)))
	for len(out) < n {
		var b strings.Builder
		for i := 0; i < 8; i++ {
			idx, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return nil, err
			}
			b.WriteByte(recoveryAlphabet[idx.Int64()])
		}
		raw := b.String()
		code := raw[:4] + "-" + raw[4:]
		if seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out, nil
}

// HashRecoveryCode normalises a code and returns its sha256 hex digest. The
// normalisation is case-insensitive and ignores dashes and spaces.
func HashRecoveryCode(code string) string {
	norm := strings.ToUpper(strings.TrimSpace(code))
	norm = strings.ReplaceAll(norm, "-", "")
	norm = strings.ReplaceAll(norm, " ", "")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}
