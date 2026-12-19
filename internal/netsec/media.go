package netsec

import (
	"bytes"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"strings"
)

const (
	// DefaultMediaCSP enforces sandboxed zero-script execution on served media.
	DefaultMediaCSP = "default-src 'none'; sandbox"
	// DefaultMediaCacheControl prevents shared proxy caching of private media.
	DefaultMediaCacheControl = "private, max-age=300"
	maxSafeFilenameLen       = 128
)

var safeInlineExtMIME = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".mp4":  "video/mp4",
	".amr":  "audio/amr",
	".silk": "audio/silk",
	".slk":  "audio/silk",
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
}

// SniffImageExt inspects leading magic bytes (up to 64 bytes) and returns the
// canonical lowercase extension for PNG, JPEG, GIF, WebP, or BMP images. It
// returns "" when the header does not match a known image signature.
func SniffImageExt(header []byte) string {
	switch {
	case len(header) >= 4 && header[0] == 0x89 && header[1] == 0x50 && header[2] == 0x4E && header[3] == 0x47:
		return ".png"
	case len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF:
		return ".jpg"
	case bytes.HasPrefix(header, []byte("GIF87a")) || bytes.HasPrefix(header, []byte("GIF89a")):
		return ".gif"
	case len(header) >= 12 && bytes.Equal(header[0:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")):
		return ".webp"
	case len(header) >= 2 && header[0] == 0x42 && header[1] == 0x4D:
		return ".bmp"
	default:
		return ""
	}
}

// SanitizeFilename produces a header-safe basename restricted to [a-zA-Z0-9._-].
// Any directory prefix, control byte, quote, whitespace, or non-ASCII rune is
// stripped or replaced with '_'.
func SanitizeFilename(name string) string {
	s := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	base := path.Base(s)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "file"
	}
	var b strings.Builder
	b.Grow(len(base))
	for i := 0; i < len(base); i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	clean := strings.TrimLeft(b.String(), ".")
	if clean == "" {
		return "file"
	}
	if len(clean) > maxSafeFilenameLen {
		ext := filepath.Ext(clean)
		if len(ext) > 0 && len(ext) < 16 {
			clean = clean[:maxSafeFilenameLen-len(ext)] + ext
		} else {
			clean = clean[:maxSafeFilenameLen]
		}
	}
	return clean
}

// SafeInlineMIME determines the Content-Type and whether inline rendering is
// permitted. Magic bytes are sniffed first (up to 64 bytes); active markup
// such as SVG, HTML, or XML is always downgraded to application/octet-stream
// with inline=false regardless of filename extension.
func SafeInlineMIME(header []byte, filename string) (mimeType string, inline bool) {
	h := header
	if len(h) > sniffHeaderCap {
		h = h[:sniffHeaderCap]
	}

	if looksLikeActiveMarkup(h) {
		return "application/octet-stream", false
	}

	if ext := SniffImageExt(h); ext != "" {
		if m, ok := safeInlineExtMIME[ext]; ok {
			return m, true
		}
	}

	// Sniff safe non-image audio/video containers.
	switch {
	case len(h) >= 8 && bytes.Equal(h[4:8], []byte("ftyp")):
		return "video/mp4", true
	case bytes.HasPrefix(h, []byte("#!AMR")):
		return "audio/amr", true
	case bytes.HasPrefix(h, []byte("#!SILK_V3")) || bytes.HasPrefix(h, []byte("\x02#!SILK_V3")):
		return "audio/silk", true
	case len(h) >= 12 && bytes.Equal(h[0:4], []byte("RIFF")) && bytes.Equal(h[8:12], []byte("WAVE")):
		return "audio/wav", true
	case bytes.HasPrefix(h, []byte("ID3")) || (len(h) >= 2 && h[0] == 0xFF && (h[1]&0xE0) == 0xE0):
		return "audio/mpeg", true
	}

	ext := strings.ToLower(filepath.Ext(SanitizeFilename(filename)))
	if m, ok := safeInlineExtMIME[ext]; ok {
		return m, true
	}
	return "application/octet-stream", false
}

func looksLikeActiveMarkup(h []byte) bool {
	trimmed := bytes.TrimPrefix(h, []byte{0xEF, 0xBB, 0xBF}) // optional UTF-8 BOM
	trimmed = bytes.TrimLeft(trimmed, " \t\r\n")
	if len(trimmed) == 0 {
		return false
	}
	lower := bytes.ToLower(trimmed)
	for _, sig := range [][]byte{
		[]byte("<svg"),
		[]byte("<?xml"),
		[]byte("<!doctype"),
		[]byte("<html"),
		[]byte("<script"),
		[]byte("<head"),
		[]byte("<body"),
		[]byte("<iframe"),
		[]byte("<object"),
		[]byte("<embed"),
	} {
		if bytes.HasPrefix(lower, sig) {
			return true
		}
	}
	return false
}

// ApplySafeMediaHeaders populates Content-Type, Content-Disposition,
// X-Content-Type-Options, Content-Security-Policy, and Cache-Control on h.
// Whitelisted media types are served inline; all other types (including SVG,
// HTML, and XML) are downgraded to application/octet-stream + attachment.
func ApplySafeMediaHeaders(h http.Header, header []byte, filename string) {
	safeName := SanitizeFilename(filename)
	mimeType, inline := SafeInlineMIME(header, safeName)
	h.Set("Content-Type", mimeType)
	if inline {
		h.Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", safeName))
	} else {
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeName))
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", DefaultMediaCSP)
	h.Set("Cache-Control", DefaultMediaCacheControl)
}
