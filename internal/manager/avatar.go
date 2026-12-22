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
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"obrt/internal/model"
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
	if err := svc.SetQQAvatar(ctx, path); err != nil {
		return err
	}
	// Business-side avatar mutation must invalidate the panel's cached copy so
	// both surfaces reflect the new picture without waiting for the TTL.
	if l.cfgUIN > 0 {
		cachePath := filepath.Join(filepath.Dir(l.cache.root), "avatar", fmt.Sprintf("%d.png", l.cfgUIN))
		_ = os.Remove(cachePath)
	}
	return nil
}

const avatarMaxBytes = 16 << 20

func materializeAvatar(ctx context.Context, root, source string) (string, func(), error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", func() {}, fmt.Errorf("avatar source is required")
	}
	var data []byte
	ext := ".png"
	if strings.HasPrefix(source, "data:") || strings.HasPrefix(source, "base64://") {
		payload := source
		if strings.HasPrefix(payload, "data:") {
			parts := strings.SplitN(payload, ",", 2)
			if len(parts) != 2 {
				return "", func() {}, fmt.Errorf("invalid avatar data URI")
			}
			payload = parts[1]
		} else {
			payload = strings.TrimPrefix(payload, "base64://")
		}
		var err error
		data, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return "", func() {}, fmt.Errorf("decode avatar: %w", err)
		}
	} else if u, err := url.Parse(source); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return "", func() {}, err
		}
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			return "", func() {}, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", func() {}, fmt.Errorf("avatar HTTP %s", resp.Status)
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, avatarMaxBytes+1))
		if err != nil {
			return "", func() {}, err
		}
		ext = filepath.Ext(u.Path)
		if ext == "" {
			ext = ".png"
		}
	} else {
		b, err := os.ReadFile(source)
		if err != nil {
			return "", func() {}, fmt.Errorf("avatar file unavailable: %w", err)
		}
		data = b
		ext = filepath.Ext(source)
		if ext == "" {
			ext = ".png"
		}
	}
	if len(data) == 0 || len(data) > avatarMaxBytes {
		return "", func() {}, fmt.Errorf("avatar size must be between 1 and %d bytes", avatarMaxBytes)
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", func() {}, fmt.Errorf("avatar is not a supported image: %w", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", func() {}, err
	}
	f, err := os.CreateTemp(root, "avatar-*")
	if err != nil {
		return "", func() {}, err
	}
	path := f.Name() + ext
	f.Close()
	if err := os.Rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		return "", func() {}, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		os.Remove(path)
		return "", func() {}, err
	}
	return path, func() { _ = os.Remove(path) }, nil
}
