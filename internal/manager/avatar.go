package manager

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/netsec"
)

func (l *qqLink) SetQQAvatar(ctx context.Context, source string) error {
	path, cleanup, err := materializeAvatar(ctx, l.cache.root, source)
	if err != nil {
		return err
	}
	defer cleanup()
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return model.ErrOffline
	}
	return svc.SetQQAvatar(ctx, path)
}

const avatarMaxBytes = 16 << 20

func materializeAvatar(ctx context.Context, root, source string) (string, func(), error) {
	return materializeAvatarWithPolicy(ctx, root, source, netsec.URLPolicy{AllowPrivate: false})
}

func materializeAvatarWithPolicy(ctx context.Context, root, source string, urlPolicy netsec.URLPolicy) (string, func(), error) {
	noop := func() {}
	source = strings.TrimSpace(source)
	if source == "" {
		return "", noop, fmt.Errorf("avatar source is required")
	}
	var data []byte
	lower := strings.ToLower(source)
	switch {
	case strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "base64://"):
		payload := source
		if strings.HasPrefix(lower, "data:") {
			parts := strings.SplitN(payload, ",", 2)
			if len(parts) != 2 {
				return "", noop, fmt.Errorf("invalid avatar data URI")
			}
			payload = parts[1]
		} else {
			payload = source[len("base64://"):]
		}
		if base64.StdEncoding.DecodedLen(len(payload)) > avatarMaxBytes+4 {
			return "", noop, fmt.Errorf("avatar size must be between 1 and %d bytes", avatarMaxBytes)
		}
		var err error
		data, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return "", noop, fmt.Errorf("decode avatar: %w", err)
		}
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		b, _, err := netsec.SafeGetBytes(ctx, source, netsec.DownloadOptions{
			Policy:   urlPolicy,
			Timeout:  30 * time.Second,
			MaxBytes: avatarMaxBytes,
		})
		if err != nil {
			return "", noop, fmt.Errorf("fetch avatar: %w", err)
		}
		data = b
	default:
		safePath, err := netsec.ResolveSafeLocalFile(source, netsec.LocalFilePolicy{
			AllowLocalFileAccess: true,
			MaxBytes:             avatarMaxBytes,
		})
		if err != nil {
			return "", noop, fmt.Errorf("avatar file unavailable: %w", err)
		}
		b, err := os.ReadFile(safePath)
		if err != nil {
			return "", noop, fmt.Errorf("avatar file unavailable: %w", err)
		}
		data = b
	}
	if len(data) == 0 || len(data) > avatarMaxBytes {
		return "", noop, fmt.Errorf("avatar size must be between 1 and %d bytes", avatarMaxBytes)
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", noop, fmt.Errorf("avatar is not a supported image: %w", err)
	}
	ext := netsec.SniffImageExt(data)
	if ext == "" {
		ext = ".png"
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", noop, err
	}
	f, err := os.CreateTemp(root, "avatar-*"+ext)
	if err != nil {
		return "", noop, err
	}
	path := f.Name()
	_ = f.Chmod(0o600)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", noop, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", noop, err
	}
	return path, func() { _ = os.Remove(path) }, nil
}
