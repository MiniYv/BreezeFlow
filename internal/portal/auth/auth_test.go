package auth

import (
	"strings"
	"testing"
)

func TestCipherRoundTripAndTamper(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	c, err := NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	plain := "contact@example.com"
	enc1, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	enc2, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if enc1 == enc2 {
		t.Fatal("encryption must use a fresh nonce")
	}
	if strings.Contains(enc1, plain) {
		t.Fatal("ciphertext leaks plaintext")
	}
	got, err := c.Decrypt(enc1)
	if err != nil || got != plain {
		t.Fatalf("decrypt got %q err %v", got, err)
	}
	// Flip the last base64 character to simulate tampering.
	tampered := enc1[:len(enc1)-1] + string(enc1[len(enc1)-1]^1)
	if _, err := c.Decrypt(tampered); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	empty, err := c.Encrypt("")
	if err != nil || empty != "" {
		t.Fatalf("empty encrypt got %q err %v", empty, err)
	}
	if out, err := c.Decrypt(""); err != nil || out != "" {
		t.Fatalf("empty decrypt got %q err %v", out, err)
	}
	if _, err := NewCipher([]byte("short")); err == nil {
		t.Fatal("short key must fail")
	}
	other, _ := NewCipher([]byte("abcdef0123456789abcdef0123456789"))
	if _, err := other.Decrypt(enc1); err == nil {
		t.Fatal("wrong key must fail")
	}
}

func TestPasswordHashArgon2(t *testing.T) {
	h1, err := HashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	h2, err := HashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h2 {
		t.Fatal("hashes must use distinct salts")
	}
	if !strings.HasPrefix(h1, "$argon2id$") {
		t.Fatalf("unexpected hash format: %q", h1)
	}
	if !VerifyPassword(h1, "password123") {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword(h1, "wrong-password") {
		t.Fatal("wrong password accepted")
	}
	if VerifyPassword("not-a-hash", "password123") {
		t.Fatal("malformed hash accepted")
	}
	if VerifyPassword(h1, "") {
		t.Fatal("empty password accepted")
	}
	if _, err := HashPassword(""); err == nil {
		t.Fatal("empty password must not hash")
	}
}

func TestTokens(t *testing.T) {
	t1, h1, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	t2, h2, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if t1 == t2 || h1 == h2 {
		t.Fatal("tokens must be unique")
	}
	if h1 != HashToken(t1) {
		t.Fatal("token hash mismatch")
	}
	if h1 == t1 {
		t.Fatal("hash must differ from token")
	}
}
