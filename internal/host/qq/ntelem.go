package qq

// ntelem.go — NT message element shapes for sendMsg.
// The bridge forwards these objects verbatim; field names are QQ's contract.

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"obrt/internal/netsec"
)

// NT element ids used by sendMsg. record/video/file follow the same QQ enum the
// verified ids below come from (pic 2, face 6, reply 7, ark 10, markdown 11):
// file 3, ptt 4, video 5. MEDIA-SEND-PLAN.md lists video as 3, but that slot is
// FILE's in every observed shape, so 5 is used here.
const (
	ntText  = 1
	ntPic   = 2
	ntFile  = 3
	ntPtt   = 4
	ntVideo = 5
	ntReply = 7
	ntFace  = 6

	atTypeOne = 1
	atTypeAll = 2
)

// OutElement is one send segment in neutral form. The manager maps OneBot
// segments onto it; this package knows only this shape, not model.
type OutElement struct {
	Type     string
	Text     string
	UIN      int64
	Name     string
	FaceID   int64
	File     string
	URL      string
	Summary  string
	Thumb    string
	ReplySeq int64
}

// ReplyRef is what a reply element needs from the target message: its server id,
// the sender (uin in senderUid, uid in senderUidStr) and the original text, which
// QQ renders inside the quote box.
type ReplyRef struct {
	MsgID     string
	SenderUin string
	SenderUID string
	Text      string
	Time      int64
}

// ReplySource resolves the message a reply points at, by its server seq.
type ReplySource func(seq int64) (ReplyRef, bool)

func baseEl(t int) map[string]any {
	return map[string]any{"elementType": t, "elementId": ""}
}

func (s *Service) textElement(content string, atType int, atUid, atNtUid string) map[string]any {
	el := baseEl(ntText)
	el["textElement"] = map[string]any{
		"content": content, "atType": atType,
		"atUid": atUid, "atTinyId": "", "atNtUid": atNtUid,
	}
	return el
}

// BuildElements converts neutral segments into NT elements.
//
// Unknown types are a named error, never a silent skip: a dropped segment would
// change what the recipient sees without any signal to the sender.
func (s *Service) BuildElements(elems []OutElement, reply ReplySource) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(elems))
	for _, e := range elems {
		switch e.Type {
		case "text":
			out = append(out, s.textElement(e.Text, 0, "", ""))
		case "at":
			if e.UIN == 0 {
				out = append(out, s.textElement("@全体成员", atTypeAll, "all", "all"))
				continue
			}
			uid, err := s.ResolveUID(strconv.FormatInt(e.UIN, 10))
			if err != nil {
				return nil, fmt.Errorf("at %d: %w", e.UIN, err)
			}
			name := e.Name
			if name == "" {
				name = strconv.FormatInt(e.UIN, 10)
			}
			out = append(out, s.textElement("@"+name, atTypeOne,
				strconv.FormatInt(e.UIN, 10), uid))
		case "face":
			ft := 1
			if e.FaceID >= 222 {
				ft = 2
			}
			el := baseEl(ntFace)
			el["faceElement"] = map[string]any{
				"faceIndex": e.FaceID, "faceType": ft, "faceText": e.Text,
			}
			out = append(out, el)
		case "reply":
			if reply == nil {
				return nil, fmt.Errorf("reply: no message index")
			}
			ref, ok := reply(e.ReplySeq)
			if !ok {
				return nil, fmt.Errorf("reply seq %d: message not seen this session", e.ReplySeq)
			}
			// Field names and value placement follow QQ's own records: the target
			// id lives in sourceMsgIdInRecords while replayMsgId stays "0", the
			// sender is a uid, and the trailing fields are required as well --
			// leaving them out makes QQ drop the element without an error.
			el := baseEl(ntReply)
			el["replyElement"] = map[string]any{
				"replayMsgId":             "0",
				"replayMsgSeq":            strconv.FormatInt(e.ReplySeq, 10),
				"replayMsgRootSeq":        "0",
				"replayMsgRootMsgId":      "0",
				"replayMsgRootCommentCnt": "0",
				"sourceMsgIdInRecords":    ref.MsgID,
				"sourceMsgText":           ref.Text,
				"sourceMsgTextElems":      []any{},
				"senderUid":               ref.SenderUin,
				"senderUidStr":            ref.SenderUID,
				"replyMsgClientSeq":       "0",
				"replyMsgTime":            strconv.FormatInt(ref.Time, 10),
				"replyMsgRevokeType":      0,
				"sourceMsgIsIncPic":       false,
				"sourceMsgExpired":        false,
				"anonymousNickName":       nil,
				"originalMsgState":        nil,
			}
			out = append(out, el)
		case "image":
			path, cleanup, err := s.resolveFile(firstNonEmptyStr(e.File, e.URL))
			if err != nil {
				return nil, fmt.Errorf("image: %w", err)
			}
			defer cleanup()
			el, err := s.picElement(path, e.Summary)
			if err != nil {
				return nil, fmt.Errorf("image: %w", err)
			}
			out = append(out, el)
		case "record":
			path, cleanup, err := s.resolveFile(firstNonEmptyStr(e.File, e.URL))
			if err != nil {
				return nil, fmt.Errorf("record: %w", err)
			}
			defer cleanup()
			silk, dur, err := audioToSilk(context.Background(), path)
			if err != nil {
				return nil, fmt.Errorf("record: %w", err)
			}
			defer os.Remove(silk)
			// Self-check the result: a low bitrate or a duration that does not match
			// the source is the audible "broken voice" failure seen in the field.
			if st, serr := os.Stat(silk); serr == nil && dur > 0 {
				kbps := float64(st.Size()) * 8 / float64(dur) / 1000
				if s.log != nil {
					s.log.Debugf("record silk dur=%ds size=%dB rate=%.1fkbps", dur, st.Size(), kbps)
				}
				if kbps < 16 {
					if s.log != nil {
						s.log.Warnf("record silk quality low: %.1fkbps (want 24), output will sound broken", kbps)
					}
				}
			}
			el, err := s.pttElement(silk, dur)
			if err != nil {
				return nil, fmt.Errorf("record: %w", err)
			}
			out = append(out, el)
		case "video":
			path, cleanup, err := s.resolveFile(firstNonEmptyStr(e.File, e.URL))
			if err != nil {
				return nil, fmt.Errorf("video: %w", err)
			}
			defer cleanup()
			meta, err := probeVideo(context.Background(), path)
			if err != nil {
				return nil, fmt.Errorf("video: %w", err)
			}
			if meta != nil && meta.ThumbPath != "" {
				defer os.Remove(meta.ThumbPath)
			}
			el, err := s.videoElement(path, meta)
			if err != nil {
				return nil, fmt.Errorf("video: %w", err)
			}
			out = append(out, el)
		case "file":
			path, cleanup, err := s.resolveFile(firstNonEmptyStr(e.File, e.URL))
			if err != nil {
				return nil, fmt.Errorf("file: %w", err)
			}
			defer cleanup()
			el, err := s.fileElement(path, e.Name)
			if err != nil {
				return nil, fmt.Errorf("file: %w", err)
			}
			out = append(out, el)
		default:
			return nil, fmt.Errorf("segment %q is not supported yet", e.Type)
		}
	}
	return out, nil
}

// picElement hashes and measures the image, copies it into QQ's rich-media
// cache (QQ uploads from there, and skipping the copy answers "rich media
// transfer failed"), then names the fields QQ's uploader expects.
func (s *Service) picElement(path, summary string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	sum := md5.Sum(data)
	hexSum := hex.EncodeToString(sum[:])
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		ext = sniffExt(data)
	}
	fileName := hexSum + ext

	mediaPath, err := s.mediaPathFor(hexSum, fileName, ntPic)
	if err != nil {
		return nil, err
	}
	_ = os.MkdirAll(filepath.Dir(mediaPath), 0o755)
	if err := os.WriteFile(mediaPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("stage into media cache: %w", err)
	}

	el := baseEl(ntPic)
	el["picElement"] = map[string]any{
		"md5HexStr":     hexSum,
		"fileSize":      strconv.Itoa(len(data)),
		"picWidth":      cfg.Width,
		"picHeight":     cfg.Height,
		"fileName":      fileName,
		"sourcePath":    mediaPath,
		"original":      true,
		"picSubType":    0,
		"fileUuid":      "",
		"fileSubId":     "",
		"thumbFileSize": 0,
		"summary":       firstNonEmptyStr(summary, "[图片]"),
	}
	return el, nil
}

// mediaPathFor asks QQ where this media file must live in its cache.
func (s *Service) mediaPathFor(hexSum, fileName string, elementType int) (string, error) {
	var p string
	if err := s.Call("mediaPath", hexSum, fileName, elementType, 0).Do(context.Background(), &p); err != nil {
		return "", err
	}
	if p == "" {
		return "", fmt.Errorf("QQ returned no media path")
	}
	return p, nil
}

// defaultMediaURLPolicy enforces SSRF protection (public hosts only) for
// remote media fetches. Package tests may pass a custom URLPolicy via
// resolveFileWithPolicy.
var defaultMediaURLPolicy = netsec.URLPolicy{AllowPrivate: false}

// resolveFile materialises any supported source into a local path and returns a
// cleanup callback that removes any temporary file created for this call.
// Caller-owned local files receive a no-op cleanup.
func (s *Service) resolveFile(src string) (string, func(), error) {
	return s.resolveFileWithPolicy(context.Background(), src, defaultMediaURLPolicy, netsec.LocalFilePolicy{AllowLocalFileAccess: true})
}

func (s *Service) resolveFileWithPolicy(ctx context.Context, src string, urlPolicy netsec.URLPolicy, localPolicy netsec.LocalFilePolicy) (string, func(), error) {
	noop := func() {}
	src = strings.TrimSpace(src)
	if src == "" {
		return "", noop, fmt.Errorf("empty source")
	}
	lower := strings.ToLower(src)
	switch {
	case strings.HasPrefix(lower, "base64://"):
		payload := src[len("base64://"):]
		if int64(base64.StdEncoding.DecodedLen(len(payload))) > netsec.DefaultMaxBase64Bytes+4 {
			return "", noop, fmt.Errorf("base64 payload exceeds limit %d bytes", netsec.DefaultMaxBase64Bytes)
		}
		b, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return "", noop, err
		}
		if int64(len(b)) > netsec.DefaultMaxBase64Bytes {
			return "", noop, fmt.Errorf("base64 payload exceeds limit %d bytes", netsec.DefaultMaxBase64Bytes)
		}
		return s.writeTemp(b)
	case strings.HasPrefix(lower, "data:"):
		i := strings.Index(src, ",")
		if i < 0 {
			return "", noop, fmt.Errorf("data uri without payload")
		}
		payload := src[i+1:]
		if int64(base64.StdEncoding.DecodedLen(len(payload))) > netsec.DefaultMaxBase64Bytes+4 {
			return "", noop, fmt.Errorf("data uri payload exceeds limit %d bytes", netsec.DefaultMaxBase64Bytes)
		}
		b, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return "", noop, err
		}
		if int64(len(b)) > netsec.DefaultMaxBase64Bytes {
			return "", noop, fmt.Errorf("data uri payload exceeds limit %d bytes", netsec.DefaultMaxBase64Bytes)
		}
		return s.writeTemp(b)
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return s.downloadTemp(ctx, src, urlPolicy)
	case strings.HasPrefix(lower, "file://"):
		resolved, err := netsec.ResolveSafeLocalFile(src, localPolicy)
		if err != nil {
			return "", noop, err
		}
		return resolved, noop, nil
	default:
		// Hard-check UNC/device prefixes and sensitive paths BEFORE resolving relative paths.
		if strings.ContainsRune(src, 0) ||
			(len(src) >= 2 && (src[0] == '\\' || src[0] == '/') && (src[1] == '\\' || src[1] == '/')) ||
			netsec.IsSensitiveLocalPath(src) {
			return "", noop, fmt.Errorf("local file blocked: %w", netsec.ErrPathBlocked)
		}
		candidate := src
		if !filepath.IsAbs(candidate) {
			root, err := dataRoot()
			if err != nil {
				return "", noop, err
			}
			candidate = filepath.Join(root, candidate)
		}
		resolved, err := netsec.ResolveSafeLocalFile(candidate, localPolicy)
		if err != nil {
			return "", noop, err
		}
		return resolved, noop, nil
	}
}

func (s *Service) downloadTemp(ctx context.Context, rawURL string, policy netsec.URLPolicy) (string, func(), error) {
	noop := func() {}
	if err := EnsurePaths(); err != nil {
		return "", noop, err
	}
	stage, err := os.CreateTemp(TempDir, "send-dl-*")
	if err != nil {
		return "", noop, err
	}
	stagePath := stage.Name()
	_ = stage.Close()
	_ = os.Remove(stagePath)

	res, err := netsec.SafeDownloadToFile(ctx, rawURL, stagePath, netsec.DownloadOptions{
		Policy:   policy,
		Timeout:  netsec.DefaultDownloadTimeout,
		MaxBytes: netsec.DefaultMaxRemoteBytes,
	})
	if err != nil {
		_ = os.Remove(stagePath)
		return "", noop, err
	}

	ext := netsec.SniffImageExt(res.HeaderBytes)
	if ext == "" {
		ext = safeURLExt(res.FinalURL)
	}
	if ext == "" {
		ext = ".bin"
	}
	finalPath := stagePath + ext
	if err := os.Rename(stagePath, finalPath); err != nil {
		_ = os.Remove(stagePath)
		return "", noop, err
	}
	return finalPath, func() { _ = os.Remove(finalPath) }, nil
}

func safeURLExt(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(u.Path))
	if len(ext) < 2 || len(ext) > 9 || ext[0] != '.' {
		return ""
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return ""
		}
	}
	return ext
}

// writeTemp stores bytes in an isolated per-call temp file (mode 0600) with a
// sniffed extension and returns a cleanup callback to remove it once staged.
func (s *Service) writeTemp(b []byte) (string, func(), error) {
	noop := func() {}
	if err := EnsurePaths(); err != nil {
		return "", noop, err
	}
	ext := sniffExt(b)
	f, err := os.CreateTemp(TempDir, "send-*"+ext)
	if err != nil {
		return "", noop, err
	}
	path := f.Name()
	_ = f.Chmod(0o600)
	if _, err := f.Write(b); err != nil {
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

// CleanTempDir removes stale temporary staging files under TempDir older than
// maxAge (or all regular staging files when maxAge <= 0).
func CleanTempDir(maxAge time.Duration) (int, error) {
	if TempDir == "" {
		if err := EnsurePaths(); err != nil {
			return 0, err
		}
	}
	entries, err := os.ReadDir(TempDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, ierr := entry.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		if maxAge > 0 && info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(TempDir, entry.Name())) == nil {
			removed++
		}
	}
	return removed, nil
}

func sniffExt(b []byte) string {
	if ext := netsec.SniffImageExt(b); ext != "" {
		return ext
	}
	return ".bin"
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// stageMedia hashes a media file, copies it into QQ's rich-media cache under
// the path QQ names for its element type, and returns the staged fields the
// three media constructors share.
func (s *Service) stageMedia(path, ext string, elementType int) (string, string, string, int, error) {
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		return "", "", "", 0, rerr
	}
	sum := md5.Sum(data)
	hexSum := hex.EncodeToString(sum[:])
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(path))
	}
	fileName := hexSum + ext
	mediaPath, err := s.mediaPathFor(hexSum, fileName, elementType)
	if err != nil {
		return "", "", "", 0, err
	}
	_ = os.MkdirAll(filepath.Dir(mediaPath), 0o755)
	if err := os.WriteFile(mediaPath, data, 0o644); err != nil {
		return "", "", "", 0, fmt.Errorf("stage into media cache: %w", err)
	}
	return hexSum, fileName, mediaPath, len(data), nil
}

// pttElement builds a voice element from an encoded silk file; duration is in
// seconds and formatType 1 means silk, voiceType 1 per the NT field table.
func (s *Service) pttElement(silkPath string, duration int64) (map[string]any, error) {
	hexSum, fileName, mediaPath, size, err := s.stageMedia(silkPath, ".slk", ntPtt)
	if err != nil {
		return nil, err
	}
	el := baseEl(ntPtt)
	el["pttElement"] = map[string]any{
		"fileName":        fileName,
		"filePath":        mediaPath,
		"md5HexStr":       hexSum,
		"fileSize":        strconv.Itoa(size),
		"duration":        duration,
		"formatType":      1,
		"voiceType":       1,
		"voiceChangeType": 0,
		"canConvert2Text": true,
		"waveAmplitudes": []int{
			0, 18, 9, 23, 16, 17, 16, 15, 44, 17, 24, 20, 14, 15, 17,
		},
		"fileSubId":         "",
		"playState":         1,
		"autoConvertText":   0,
		"storeID":           0,
		"otherBusinessInfo": map[string]any{"aiVoiceType": 0},
	}
	return el, nil
}

// videoElement builds a video element; duration is milliseconds as QQ's own
// records carry it, and the probe already staged the first-frame thumbnail
// next to the source for QQ to pick up via filePath conventions.
func (s *Service) videoElement(path string, meta *VideoMeta) (map[string]any, error) {
	hexSum, fileName, mediaPath, size, err := s.stageMedia(path, ".mp4", ntVideo)
	if err != nil {
		return nil, err
	}
	thumb, thumbBytes, thumbMD5, thumbW, thumbH := videoThumb(mediaPath, hexSum, meta.ThumbPath)
	el := baseEl(ntVideo)
	el["videoElement"] = map[string]any{
		"fileName":    fileName,
		"filePath":    mediaPath,
		"videoMd5":    hexSum,
		"md5HexStr":   hexSum,
		"fileSize":    strconv.Itoa(size),
		"fileTime":    meta.DurationMS / 1000,
		"duration":    meta.DurationMS,
		"picWidth":    meta.Width,
		"picHeight":   meta.Height,
		"thumbPath":   thumb,
		"thumbSize":   thumbBytes,
		"thumbMd5":    thumbMD5,
		"thumbWidth":  thumbW,
		"thumbHeight": thumbH,
		"fileFormat":  0,
		"transStatus": 0,
		"progress":    0,
		"fileUuid":    "",
		"fileSubId":   "",
	}
	return el, nil
}

// fileElement builds a file element. QQ's sendMsg accepts it like any other
// element; the md5 is exposed under both spellings observed in NT records.
func (s *Service) fileElement(path, name string) (map[string]any, error) {
	hexSum, _, mediaPath, size, err := s.stageMedia(path, "", ntFile)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = filepath.Base(path)
	}
	el := baseEl(ntFile)
	el["fileElement"] = map[string]any{
		"fileName":  name,
		"filePath":  mediaPath,
		"md5HexStr": hexSum,
		"fileMd5":   hexSum,
		"fileSize":  strconv.Itoa(size),
		"fileUuid":  "",
		"fileSubId": "",
	}
	return el, nil
}

// videoThumb writes the first-frame thumbnail where QQ's uploader looks for it:
// nt_data/Video/<month>/Thumb/<videoMd5>_0.png. Any other location is ignored
// and the send answers "rich media transfer failed".
func videoThumb(videoMediaPath, videoMd5, thumbSrc string) (map[string]any, int, string, int64, int64) {
	if thumbSrc == "" {
		return map[string]any{}, 0, "", 0, 0
	}
	data, err := os.ReadFile(thumbSrc)
	if err != nil {
		return map[string]any{}, 0, "", 0, 0
	}
	sum := md5.Sum(data)
	thumbMD5 := hex.EncodeToString(sum[:])
	dir := filepath.Join(filepath.Dir(filepath.Dir(videoMediaPath)), "Thumb")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return map[string]any{}, 0, "", 0, 0
	}
	name := videoMd5 + "_0.png"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return map[string]any{}, 0, "", 0, 0
	}
	var w, h int64
	if cfg, _, derr := image.DecodeConfig(bytes.NewReader(data)); derr == nil {
		w, h = int64(cfg.Width), int64(cfg.Height)
	}
	return map[string]any{name: path}, len(data), thumbMD5, w, h
}
