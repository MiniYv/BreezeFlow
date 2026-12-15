package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

const videoConfirmInterval = 300 * time.Millisecond

// videoReadTimeout bounds one recentMsgs read. goq runs recentMsgs on a fast
// lane so it normally answers in milliseconds; the margin covers a native DB
// stall without aborting the media baseline read.
const videoReadTimeout = 8 * time.Second

func containsMedia(elems []map[string]any) bool {
	for _, elem := range elems {
		if elem["videoElement"] != nil || elem["picElement"] != nil || elem["pttElement"] != nil || elem["fileElement"] != nil {
			return true
		}
	}
	return false
}

type videoSendRow struct {
	stagedMessage
	SendStatus int `json:"sendStatus"`
}

func completedMediaID(rows []videoSendRow, before map[string]bool, key string) string {
	for _, row := range rows {
		if row.MsgID != "" && !before[row.MsgID] && row.SendType == 1 && row.SendStatus == 2 && stagedMessageKey(row.stagedMessage) == key {
			return row.MsgID
		}
	}
	return ""
}

func confirmedVideo(rows []videoSendRow, before map[string]bool, key string) bool {
	return completedMediaID(rows, before, key) != ""
}

func (s *Service) videoRows(ctx context.Context, chat int, peer string) ([]videoSendRow, error) {
	readCtx, cancel := context.WithTimeout(ctx, videoReadTimeout)
	defer cancel()
	raw, err := s.RecentRaw(readCtx, chat, peer, 50)
	if err != nil {
		return nil, err
	}
	var rows []videoSendRow
	err = json.Unmarshal(raw, &rows)
	return rows, err
}

// QQ can finish the upload without settling its native send promise.
func (s *Service) sendMediaConfirmed(ctx context.Context, chat int, peer string, elems []map[string]any) (string, error) {
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := nativeElementKey(elems)
	if key == "" {
		return "", fmt.Errorf("media send has no stable content identity")
	}
	rows, err := s.videoRows(ctx, chat, peer)
	if err != nil {
		return "", fmt.Errorf("read media send baseline: %w", err)
	}
	before := make(map[string]bool, len(rows))
	for _, row := range rows {
		before[row.MsgID] = true
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		var reply sendReply
		err := s.Call("sendMsg", chat, peer, elems).do(callCtx, &reply)
		if err == nil && reply.Result != 0 {
			err = fmt.Errorf("QQ rejected the media: result=%d %s", reply.Result, reply.ErrMsg)
		}
		result <- err
	}()
	ticker := time.NewTicker(videoConfirmInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-result:
			result = nil
			if err != nil {
				rows, readErr := s.videoRows(ctx, chat, peer)
				if id := completedMediaID(rows, before, key); readErr == nil && id != "" {
					return id, nil
				}
				return "", err
			}
			// Native acceptance is not proof that the upload completed.
		case <-ticker.C:
			rows, err := s.videoRows(ctx, chat, peer)
			if id := completedMediaID(rows, before, key); err == nil && id != "" {
				return id, nil
			}
		case <-ctx.Done():
			return "", fmt.Errorf("media completion not confirmed: %w", ctx.Err())
		}
	}
}
