package manager

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

var hex32RE = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// FetchCustomFaces lists the account's saved stickers in the OneBot shape.
func (l *qqLink) FetchCustomFaces(ctx context.Context, count int) ([]model.CustomFace, error) {
	svc := l.service()
	if svc == nil {
		return nil, model.ErrOffline
	}
	list, err := svc.FetchCustomFaces(ctx, count)
	if err != nil {
		return nil, err
	}
	out := make([]model.CustomFace, 0, len(list))
	for _, f := range list {
		out = append(out, model.CustomFace{FaceID: f.ResID, EmoID: f.EmoID, MD5: f.MD5, URL: f.URL, Desc: f.Desc, EmoPath: f.EmoPath})
	}
	return out, nil
}

// AddCustomFace materialises the source and uploads it as a saved sticker.
func (l *qqLink) AddCustomFace(ctx context.Context, source, name string) (string, error) {
	path, md5hex, size, base, cleanup, err := materializeCustomFace(ctx, l.cache.root, source, name)
	if err != nil {
		return "", err
	}
	defer cleanup()
	svc := l.service()
	if svc == nil {
		return "", model.ErrOffline
	}
	if err := svc.AddCustomFace(ctx, qq.AddCustomFaceArg{
		EmojiID: "", PackageID: 0, EmojiPath: path,
		FileSize: fmt.Sprintf("%d", size), FileName: base, MD5: md5hex,
		IsMarkFace: false, IsOrigin: true,
	}); err != nil {
		return "", err
	}
	// The native add reply carries no emoji_id, so resolve it from the list.
	return l.resolveAddedFace(ctx, svc, md5hex)
}

// resolveAddedFace finds the new sticker resId, retrying briefly for list lag.
func (l *qqLink) resolveAddedFace(ctx context.Context, svc *qq.Service, md5hex string) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		list, err := svc.FetchCustomFaces(ctx, 1000)
		if err != nil {
			lastErr = err
			continue
		}
		for _, f := range list {
			if strings.EqualFold(f.MD5, md5hex) && f.ResID != "" {
				return f.ResID, nil
			}
		}
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("custom face added but emoji_id not found for md5 %s", md5hex)
}

// DeleteCustomFace removes one saved sticker by its resId or md5.
func (l *qqLink) DeleteCustomFace(ctx context.Context, faceID string) error {
	svc := l.service()
	if svc == nil {
		return model.ErrOffline
	}
	f, err := l.resolveFace(ctx, svc, faceID)
	if err != nil {
		return err
	}
	return svc.DeleteCustomFace(ctx, []string{f.ResID})
}

// ModifyCustomFace rewrites one sticker's remark.
func (l *qqLink) ModifyCustomFace(ctx context.Context, faceID, name string) error {
	svc := l.service()
	if svc == nil {
		return model.ErrOffline
	}
	f, err := l.resolveFace(ctx, svc, faceID)
	if err != nil {
		return err
	}
	return svc.ModifyCustomFace(ctx, []qq.CustomFaceModifyItem{{
		EmojiID: f.EmoID, ResID: f.ResID, MD5: f.MD5, Desc: name,
	}})
}

// MoveCustomFaceToFront reorders the saved-sticker list via the OIDB two-step
// the bridge speaks (0x902f order then 0x902e upload).
func (l *qqLink) MoveCustomFaceToFront(ctx context.Context, faceID string) error {
	svc := l.service()
	if svc == nil {
		return model.ErrOffline
	}
	f, err := l.resolveFace(ctx, svc, faceID)
	if err != nil {
		return err
	}
	return svc.MoveCustomFace(ctx, f.ResID)
}

// resolveFace maps a resId or 32-hex md5 onto one native list entry.
func (l *qqLink) resolveFace(ctx context.Context, svc *qq.Service, faceID string) (qq.CustomFace, error) {
	faceID = strings.TrimSpace(faceID)
	list, err := svc.FetchCustomFaces(ctx, 1000)
	if err != nil {
		return qq.CustomFace{}, err
	}
	byMD5 := hex32RE.MatchString(faceID)
	for _, f := range list {
		if byMD5 {
			if strings.EqualFold(f.MD5, faceID) {
				return f, nil
			}
		} else if f.ResID == faceID {
			return f, nil
		}
	}
	return qq.CustomFace{}, fmt.Errorf("custom face not found: %s", faceID)
}

// materializeCustomFace turns a local path, http(s) URL, base64 or data URI into
// a local file and returns its md5, size and base name for the native upload.
func materializeCustomFace(ctx context.Context, root, source, name string) (string, string, int64, string, func(), error) {
	noop := func() {}
	source = strings.TrimSpace(source)
	if source == "" {
		return "", "", 0, "", noop, fmt.Errorf("custom face source is required")
	}
	data, ext := []byte(nil), ".png"
	switch {
	case strings.HasPrefix(source, "base64://"):
		b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(source, "base64://"))
		if err != nil {
			return "", "", 0, "", noop, fmt.Errorf("decode base64: %w", err)
		}
		data = b
	case strings.HasPrefix(source, "data:"):
		i := strings.Index(source, ",")
		if i < 0 {
			return "", "", 0, "", noop, fmt.Errorf("data uri without payload")
		}
		b, err := base64.StdEncoding.DecodeString(source[i+1:])
		if err != nil {
			return "", "", 0, "", noop, fmt.Errorf("decode data uri: %w", err)
		}
		data = b
	case strings.HasPrefix(source, "http://"), strings.HasPrefix(source, "https://"):
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return "", "", 0, "", noop, err
		}
		// QQ rich-media hosts reject requests without a referer; the emoji CDN
		// needs one or it serves an error page that fails image decode.
		req.Header.Set("Referer", "https://qun.qq.com/")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			return "", "", 0, "", noop, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", "", 0, "", noop, fmt.Errorf("custom face HTTP %s", resp.Status)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return "", "", 0, "", noop, err
		}
		data = b
		if u, perr := url.Parse(source); perr == nil {
			if e := filepath.Ext(u.Path); e != "" {
				ext = e
			}
		}
	default:
		path := source
		if strings.HasPrefix(source, "file://") {
			path = strings.TrimPrefix(source, "file://")
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", "", 0, "", noop, fmt.Errorf("custom face file unavailable: %w", err)
		}
		data = b
		if e := filepath.Ext(path); e != "" {
			ext = e
		}
	}
	if len(data) == 0 {
		return "", "", 0, "", noop, fmt.Errorf("custom face is empty")
	}
	sum := md5.Sum(data)
	md5hex := hex.EncodeToString(sum[:])
	base := strings.TrimSpace(name)
	if base == "" {
		base = "face"
	}
	if filepath.Ext(base) == "" {
		base += ext
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", "", 0, "", noop, err
	}
	f, err := os.CreateTemp(root, "face-*"+ext)
	if err != nil {
		return "", "", 0, "", noop, err
	}
	path := f.Name()
	f.Close()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		os.Remove(path)
		return "", "", 0, "", noop, err
	}
	return path, md5hex, int64(len(data)), base, func() { _ = os.Remove(path) }, nil
}
