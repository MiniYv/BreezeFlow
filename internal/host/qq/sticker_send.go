package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// isStickerElems reports whether the built message carries a favorite sticker
// (picElement with picSubType=1). QQ's echo may omit md5HexStr or keep
// sendStatus != 2, and a reply element also changes the echo element set.
func isStickerElems(elems []map[string]any) bool {
	return stickerPic(elems) != nil
}

// stickerPic finds the favorite-sticker picElement even when a reply leads.
func stickerPic(elems []map[string]any) map[string]any {
	for _, el := range elems {
		pic, ok := el["picElement"].(map[string]any)
		if !ok {
			continue
		}
		switch v := pic["picSubType"].(type) {
		case int:
			if v == 1 {
				return pic
			}
		case int64:
			if v == 1 {
				return pic
			}
		case float64:
			if v == 1 {
				return pic
			}
		}
	}
	return nil
}

type stickerRow struct {
	MsgID      string            `json:"msgId"`
	SendType   int               `json:"sendType"`
	SendStatus int               `json:"sendStatus"`
	Elements   []json.RawMessage `json:"elements"`
}

// stickerElementKey extracts the media identity fields from one raw element.
func stickerElementKey(raw json.RawMessage) (detail string, hashes []string) {
	var el map[string]json.RawMessage
	if json.Unmarshal(raw, &el) != nil {
		return "", nil
	}
	if p, ok := el["picElement"]; ok && len(p) > 0 && string(p) != "null" {
		var pic struct {
			MD5        string `json:"md5HexStr"`
			FileName   string `json:"fileName"`
			PicSubType int64  `json:"picSubType"`
			Summary    string `json:"summary"`
			FileSize   string `json:"fileSize"`
		}
		if json.Unmarshal(p, &pic) == nil {
			detail = fmt.Sprintf("pic(md5=%s file=%s sub=%d sum=%s size=%s)", pic.MD5, pic.FileName, pic.PicSubType, pic.Summary, pic.FileSize)
			if pic.MD5 != "" {
				hashes = append(hashes, strings.ToLower(strings.TrimSpace(pic.MD5)))
			}
			if pic.FileName != "" {
				base := strings.ToLower(filepath.Base(strings.ReplaceAll(pic.FileName, "\\", "/")))
				hashes = append(hashes, base)
				if dot := strings.LastIndex(base, "."); dot > 0 {
					hashes = append(hashes, base[:dot])
				}
			}
		}
	}
	if m, ok := el["marketFaceElement"]; ok && len(m) > 0 && string(m) != "null" {
		var mf struct {
			EmojiID  string `json:"emojiId"`
			Key      string `json:"key"`
			FaceName string `json:"faceName"`
		}
		if json.Unmarshal(m, &mf) == nil {
			d := fmt.Sprintf("marketFace(emojiId=%s key=%s faceName=%s)", mf.EmojiID, mf.Key, mf.FaceName)
			if detail != "" {
				detail += " " + d
			} else {
				detail = d
			}
			if mf.EmojiID != "" {
				hashes = append(hashes, strings.ToLower(strings.TrimSpace(mf.EmojiID)))
			}
			if mf.Key != "" {
				hashes = append(hashes, strings.ToLower(strings.TrimSpace(mf.Key)))
			}
		}
	}
	return detail, hashes
}

func stickerRowDetail(rows []stickerRow, msgID, wantMD5, wantFile string) (string, bool) {
	var parts []string
	matched := false
	for _, elem := range rowsElementSet(rows, msgID) {
		detail, hashes := stickerElementKey(elem)
		if detail != "" {
			parts = append(parts, detail)
		}
		if !matched {
			for _, h := range hashes {
				if h == "" {
					continue
				}
				if h == wantMD5 || h == wantFile || (wantMD5 != "" && strings.HasPrefix(h, wantMD5)) {
					matched = true
					break
				}
			}
		}
	}
	return strings.Join(parts, " "), matched
}

// rowsElementSet returns the raw elements of the row with msgID.
func rowsElementSet(rows []stickerRow, msgID string) []json.RawMessage {
	for _, r := range rows {
		if r.MsgID == msgID {
			return r.Elements
		}
	}
	return nil
}

func parseStickerRows(raw []byte) ([]stickerRow, error) {
	var rows []stickerRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// stickerLog is send-path telemetry for the sticker polling/confirmation loop.
// It stays at debug: the send itself already answers through the action retcode,
// so this per-row polling noise never belongs on the operator console.
func (s *Service) stickerLog(format string, args ...any) {
	if s.log != nil {
		s.log.Debugf(format, args...)
	}
}

// sendStickerConfirmed sends a sticker and polls recent messages with tolerant
// matching (md5/fileName/marketFace id), since QQ's echo for favorite faces can
// drop md5HexStr or keep a non-final sendStatus.
func (s *Service) sendStickerConfirmed(ctx context.Context, chat int, peer string, elems []map[string]any) (string, error) {
	sendCtx := ctx
	var cancel context.CancelFunc
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > 20*time.Second {
		sendCtx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	wantMD5 := ""
	wantFile := ""
	wantDetail := ""
	if pic := stickerPic(elems); pic != nil {
		if v, ok := pic["md5HexStr"].(string); ok {
			wantMD5 = strings.ToLower(strings.TrimSpace(v))
		}
		if v, ok := pic["fileName"].(string); ok {
			wantFile = strings.ToLower(filepath.Base(strings.ReplaceAll(v, "\\", "/")))
		}
		if b, err := json.Marshal(pic); err == nil {
			wantDetail = truncateForLog(string(b), 400)
		}
	}
	s.stickerLog("sticker send element md5=%s file=%s detail=%s", wantMD5, wantFile, wantDetail)

	raw, err := s.RecentRaw(sendCtx, chat, peer, 50)
	if err != nil {
		return "", fmt.Errorf("read sticker send baseline: %w", err)
	}
	baseRows, err := parseStickerRows(raw)
	if err != nil {
		return "", fmt.Errorf("parse sticker send baseline: %w", err)
	}
	before := make(map[string]bool, len(baseRows))
	for _, r := range baseRows {
		before[r.MsgID] = true
	}

	var reply sendReply
	if err := s.Call("sendMsg", chat, peer, elems).Do(sendCtx, &reply); err != nil {
		return "", err
	}
	if reply.Result != 0 {
		return "", fmt.Errorf("QQ rejected the sticker: result=%d %s", reply.Result, reply.ErrMsg)
	}

	seen := map[string]bool{}
	t0 := time.Now()
	for {
		raw, rerr := s.RecentRaw(sendCtx, chat, peer, 50)
		if rerr != nil {
			s.stickerLog("sticker poll recentMsgs err=%v", rerr)
		} else if rows, perr := parseStickerRows(raw); perr != nil {
			s.stickerLog("sticker poll parse err=%v", perr)
		} else {
			for _, row := range rows {
				if row.MsgID == "" || before[row.MsgID] {
					continue
				}
				detail, matched := stickerRowDetail(rows, row.MsgID, wantMD5, wantFile)
				if !seen[row.MsgID] || matched {
					seen[row.MsgID] = true
					s.stickerLog("sticker row msg=%s sendType=%d sendStatus=%d match=%v detail=%s", row.MsgID, row.SendType, row.SendStatus, matched, truncateForLog(detail, 400))
				}
				if matched && row.SendType == 1 {
					s.stickerLog("sticker confirmed msg=%s cost=%dms status=%d", row.MsgID, time.Since(t0).Milliseconds(), row.SendStatus)
					return row.MsgID, nil
				}
			}
		}
		select {
		case <-sendCtx.Done():
			return "", fmt.Errorf("sticker completion not confirmed: %w", sendCtx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func truncateForLog(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
