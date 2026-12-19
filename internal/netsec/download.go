package netsec

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultMaxRemoteBytes is the default 512 MiB cap for remote downloads.
	DefaultMaxRemoteBytes int64 = 512 << 20
	// DefaultMaxLocalBytes is the default 2 GiB cap for local file access.
	DefaultMaxLocalBytes int64 = 2 << 30
	// DefaultMaxBase64Bytes is the default 128 MiB cap for decoded base64 data.
	DefaultMaxBase64Bytes int64 = 128 << 20

	maxDownloadHeaderValLen = 1024
	sniffHeaderCap          = 64
)

// DownloadOptions configures SafeGetBytes and SafeDownloadToFile.
type DownloadOptions struct {
	Policy       URLPolicy
	Timeout      time.Duration     // end-to-end deadline including body read; default 60s
	MaxBytes     int64             // default 512 MiB
	MaxRedirects int               // 0 means default (5); < 0 disables redirects; > 10 clamped to 10
	NoRedirects  bool              // if true, disables all redirects
	Headers      map[string]string // filtered through SanitizeDownloadHeaders
	Client       *http.Client      // optional preconfigured client (nil creates NewSafeHTTPClient)
}

// DownloadResult describes a completed safe download.
type DownloadResult struct {
	Path        string
	FinalURL    string
	ContentType string
	Size        int64
	MD5Hex      string
	HeaderBytes []byte // up to first 64 bytes for magic sniffing
}

// SanitizeDownloadHeaders filters caller-supplied HTTP headers down to a safe
// allowlist (User-Agent, Referer, Accept, Accept-Language), strips CR/LF/NUL
// control bytes, and bounds each value to 1024 bytes.
func SanitizeDownloadHeaders(headers map[string]string) http.Header {
	out := make(http.Header)
	for k, v := range headers {
		canonical, ok := allowedDownloadHeaderKey(k)
		if !ok {
			continue
		}
		clean := stripControlChars(v)
		clean = strings.TrimSpace(clean)
		if clean == "" {
			continue
		}
		if len(clean) > maxDownloadHeaderValLen {
			clean = clean[:maxDownloadHeaderValLen]
		}
		out.Set(canonical, clean)
	}
	return out
}

func allowedDownloadHeaderKey(k string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "user-agent":
		return "User-Agent", true
	case "referer":
		return "Referer", true
	case "accept":
		return "Accept", true
	case "accept-language":
		return "Accept-Language", true
	default:
		return "", false
	}
}

func stripControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
}

func resolveDownloadConfig(opts DownloadOptions) (time.Duration, int64, int) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultDownloadTimeout
	} else if timeout > MaxDownloadTimeout {
		timeout = MaxDownloadTimeout
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRemoteBytes
	}
	var maxRedir int
	switch {
	case opts.NoRedirects || opts.MaxRedirects < 0:
		maxRedir = 0
	case opts.MaxRedirects == 0:
		maxRedir = DefaultMaxRedirects
	case opts.MaxRedirects > MaxAllowedRedirects:
		maxRedir = MaxAllowedRedirects
	default:
		maxRedir = opts.MaxRedirects
	}
	return timeout, maxBytes, maxRedir
}

func prepareDownloadRequest(ctx context.Context, rawURL string, opts DownloadOptions) (context.Context, func(), *http.Client, *http.Request, int64, error) {
	if _, err := ValidateRemoteURL(rawURL, opts.Policy); err != nil {
		return nil, nil, nil, nil, 0, err
	}
	timeout, maxBytes, maxRedir := resolveDownloadConfig(opts)
	if ctx == nil {
		ctx = context.Background()
	}
	dlCtx, cancel := context.WithTimeout(ctx, timeout)

	client := opts.Client
	ownedClient := false
	if client == nil {
		client = NewSafeHTTPClient(timeout, opts.Policy, maxRedir)
		ownedClient = true
	}
	cleanup := func() {
		if ownedClient {
			client.CloseIdleConnections()
		}
		cancel()
	}
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, strings.TrimSpace(rawURL), nil)
	if err != nil {
		cleanup()
		return nil, nil, nil, nil, 0, fmt.Errorf("netsec: build request: %w", err)
	}
	for k, vals := range SanitizeDownloadHeaders(opts.Headers) {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	return dlCtx, cleanup, client, req, maxBytes, nil
}

// SafeGetBytes downloads rawURL into memory while enforcing SSRF validation,
// DNS pinning, total deadline across redirects and body reads, Content-Length
// pre-check, and streaming byte limits.
func SafeGetBytes(ctx context.Context, rawURL string, opts DownloadOptions) ([]byte, *DownloadResult, error) {
	_, cleanup, client, req, maxBytes, err := prepareDownloadRequest(ctx, rawURL, opts)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("netsec: remote HTTP %s", resp.Status)
	}
	if resp.ContentLength > maxBytes {
		return nil, nil, fmt.Errorf("netsec: content length %d exceeds limit %d", resp.ContentLength, maxBytes)
	}

	var buf bytes.Buffer
	if resp.ContentLength > 0 && resp.ContentLength <= 4<<20 {
		buf.Grow(int(resp.ContentLength))
	}
	hasher := md5.New()
	limited := io.LimitReader(resp.Body, maxBytes+1)
	n, err := io.Copy(io.MultiWriter(&buf, hasher), limited)
	if err != nil {
		return nil, nil, fmt.Errorf("netsec: read body: %w", err)
	}
	if n > maxBytes {
		return nil, nil, fmt.Errorf("netsec: response body exceeds limit %d bytes", maxBytes)
	}

	data := buf.Bytes()
	headLen := len(data)
	if headLen > sniffHeaderCap {
		headLen = sniffHeaderCap
	}
	head := make([]byte, headLen)
	copy(head, data[:headLen])

	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	res := &DownloadResult{
		FinalURL:    finalURL,
		ContentType: resp.Header.Get("Content-Type"),
		Size:        n,
		MD5Hex:      hex.EncodeToString(hasher.Sum(nil)),
		HeaderBytes: head,
	}
	return data, res, nil
}

// SafeDownloadToFile streams rawURL directly to dstPath (mode 0600) using a
// temporary staging file in the destination directory, calculating MD5 and
// capturing up to 64 header bytes on the fly. On any error or byte-limit
// overflow, the file is closed and removed so no partial residue remains.
func SafeDownloadToFile(ctx context.Context, rawURL, dstPath string, opts DownloadOptions) (*DownloadResult, error) {
	if strings.TrimSpace(dstPath) == "" {
		return nil, errors.New("netsec: destination path is empty")
	}
	_, cleanup, client, req, maxBytes, err := prepareDownloadRequest(ctx, rawURL, opts)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("netsec: remote HTTP %s", resp.Status)
	}
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("netsec: content length %d exceeds limit %d", resp.ContentLength, maxBytes)
	}

	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("netsec: create destination dir: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, ".netsec-dl-*")
	if err != nil {
		return nil, fmt.Errorf("netsec: create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		// Chmod may be a no-op on some filesystems; continue if unsupported,
		// otherwise clean up on fatal error.
		if !errors.Is(err, os.ErrPermission) {
			_ = err
		}
	}

	hasher := md5.New()
	headCapture := &prefixCapture{limit: sniffHeaderCap}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	n, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher, headCapture), limited)
	if copyErr != nil {
		cleanupTmp()
		return nil, fmt.Errorf("netsec: stream body: %w", copyErr)
	}
	if n > maxBytes {
		cleanupTmp()
		return nil, fmt.Errorf("netsec: response body exceeds limit %d bytes", maxBytes)
	}
	if closeErr := tmpFile.Close(); closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("netsec: close temp file: %w", closeErr)
	}

	if renameErr := replaceFile(tmpPath, dstPath); renameErr != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("netsec: commit downloaded file: %w", renameErr)
	}

	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return &DownloadResult{
		Path:        dstPath,
		FinalURL:    finalURL,
		ContentType: resp.Header.Get("Content-Type"),
		Size:        n,
		MD5Hex:      hex.EncodeToString(hasher.Sum(nil)),
		HeaderBytes: headCapture.Bytes(),
	}, nil
}

func replaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err != nil {
		// On Windows, Rename over an existing destination may fail; remove target and retry.
		_ = os.Remove(dst)
		return os.Rename(src, dst)
	}
	return nil
}

type prefixCapture struct {
	limit int
	buf   []byte
}

func (p *prefixCapture) Write(b []byte) (int, error) {
	if rem := p.limit - len(p.buf); rem > 0 {
		take := len(b)
		if take > rem {
			take = rem
		}
		p.buf = append(p.buf, b[:take]...)
	}
	return len(b), nil
}

func (p *prefixCapture) Bytes() []byte {
	out := make([]byte, len(p.buf))
	copy(out, p.buf)
	return out
}
