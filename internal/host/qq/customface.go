package qq

import (
	"context"
	"encoding/json"
	"fmt"
)

// CustomFace is one saved sticker as the native fetch reports it.
type CustomFace struct {
	EmoID   int64  `json:"emoId"`
	ResID   string `json:"resId"`
	MD5     string `json:"md5"`
	URL     string `json:"url"`
	Desc    string `json:"desc"`
	EmoPath string `json:"emoPath"`
}

// FetchCustomFaces lists the account's saved stickers (收藏表情).
func (s *Service) FetchCustomFaces(ctx context.Context, count int) ([]CustomFace, error) {
	if count <= 0 {
		count = 100
	}
	var out []CustomFace
	if err := s.Call("fetchFavEmoji", count).Do(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// AddCustomFaceArg is the native addFavEmoji payload. Go fills every field so the
// bridge stays a pure name-to-call lookup.
type AddCustomFaceArg struct {
	EmojiID    string `json:"emojiId"`
	PackageID  int    `json:"packageId"`
	EmojiPath  string `json:"emojiPath"`
	FileSize   string `json:"fileSize"`
	FileName   string `json:"fileName"`
	MD5        string `json:"md5"`
	IsMarkFace bool   `json:"isMarkFace"`
	IsOrigin   bool   `json:"isOrigin"`
}

// AddCustomFace uploads one image into the saved stickers.
func (s *Service) AddCustomFace(ctx context.Context, arg AddCustomFaceArg) error {
	return s.checkFaceResult(ctx, "addFavEmoji", arg)
}

// DeleteCustomFace removes saved stickers by resId.
func (s *Service) DeleteCustomFace(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("no sticker ids to delete")
	}
	return s.checkFaceResult(ctx, "deleteFavEmoji", ids)
}

// CustomFaceModifyItem is one native modifyFavEmojiDesc entry.
type CustomFaceModifyItem struct {
	EmojiID int64  `json:"emojiId"`
	ResID   string `json:"resId"`
	MD5     string `json:"md5"`
	Desc    string `json:"desc"`
}

// MarshalJSON emits both emoId and emojiId: the native list uses emoId, while
// older callers wrote emojiId, and the parser may read either spelling.
func (i CustomFaceModifyItem) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{
		"emoId":   i.EmojiID,
		"emojiId": i.EmojiID,
		"resId":   i.ResID,
		"md5":     i.MD5,
		"desc":    i.Desc,
	})
}

// ModifyCustomFace rewrites one sticker's remark.
func (s *Service) ModifyCustomFace(ctx context.Context, items []CustomFaceModifyItem) error {
	if len(items) == 0 {
		return fmt.Errorf("no sticker to modify")
	}
	return s.checkFaceResult(ctx, "modifyFavEmojiDesc", items)
}

// checkFaceResult decodes the {result, errMsg} the bridge normalises the native
// calls to; a non-zero result is QQ refusing the request.
func (s *Service) checkFaceResult(ctx context.Context, name string, args ...any) error {
	var r struct {
		Result int    `json:"result"`
		ErrMsg string `json:"errMsg"`
	}
	if err := s.Call(name, args...).Do(ctx, &r); err != nil {
		return err
	}
	if r.Result != 0 {
		return fmt.Errorf("qq rejected %s: result=%d %s", name, r.Result, r.ErrMsg)
	}
	return nil
}

// MoveCustomFace reorders the saved-sticker list via the OIDB two-step the
// bridge speaks (0x902f order + 0x902e upload). emojiID is the resId.
func (s *Service) MoveCustomFace(ctx context.Context, emojiID string) error {
	return s.checkFaceResult(ctx, "moveCustomFace", emojiID)
}
