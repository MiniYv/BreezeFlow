package boot

// tokenstore.go — WebUI token persistence.
//
// Rules the operator set:
//   - a custom token read from obrt.json (webui.token) is encrypted and written
//     back into the same field as hex ciphertext; the plaintext never stays on
//     disk;
//   - on the next boot the hex block is detected by length and charset and
//     decrypted with the machine fingerprint;
//   - a generated temporary token is written in plaintext for local recovery and
//     printed once at startup; a configured permanent token remains encrypted.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"crypto/sha256"
	"golang.org/x/crypto/pbkdf2"
)

// machineKey derives 32 bytes from this machine and a stable scope path.
//
// The scope must be the data directory, not the binary's location: moving the
// executable (for example into bin/) otherwise changes the key and locks the
// operator out of their own panel.
func machineKey(scope string) []byte {
	host, _ := os.Hostname()
	material := host + "|" + scope + "|breezeflow-token-v1"
	return pbkdf2.Key([]byte(material), []byte("bf-webui-salt"), 600000, 32, sha256.New)
}

// keyScopes lists the places a stored token might have been sealed under, newest
// first: the data directory, then the old binary-relative forms. A match is
// re-sealed under the data directory so the list converges to one entry.
func keyScopes(dataDir string) []string {
	out := []string{dataDir}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		out = append(out, dir, filepath.Dir(dir))
	}
	return out
}

// decryptTokenAny opens a stored token using whichever scope still matches.
func decryptTokenAny(stored, dataDir string) (string, error) {
	var lastErr error
	for _, scope := range keyScopes(dataDir) {
		if token, err := decryptToken(stored, scope); err == nil && token != "" {
			return token, nil
		} else if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("token does not match any known scope")
	}
	return "", lastErr
}

// encryptToken seals the token; output is base64 for tidy file storage.
func encryptToken(token, installDir string) (string, error) {
	block, err := aes.NewCipher(machineKey(installDir))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(token), nil)
	return hex.EncodeToString(sealed), nil
}

// decryptToken opens a stored token back into plaintext.
func decryptToken(stored, installDir string) (string, error) {
	raw, err := hex.DecodeString(stored)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(machineKey(installDir))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("token file too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// saveToken writes the encrypted form; the caller decides persistence.
func saveToken(dataDir, token string) error {
	sealed, err := encryptToken(token, dataDir)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir, "webui-token"), []byte(sealed), 0o600)
}

// loadToken reads the encrypted form back into plaintext.
func loadToken(dataDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, "webui-token"))
	if err != nil {
		return "", err
	}
	return decryptTokenAny(string(b), dataDir)
}

// saveTemporaryToken writes the current ephemeral token in plaintext so the
// operator can recover it from data/webui-token; the value is replaced every boot.
func saveTemporaryToken(dataDir, token string) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir, "webui-token"), []byte(token), 0o600)
}
