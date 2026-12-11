package model

// CustomFace is one saved sticker (收藏表情) as the host reports it. FaceID is
// the stable resId the other custom-face actions address; MD5 is the 32-char
// content hash, accepted as an alternate identifier.
type CustomFace struct {
	FaceID  string `json:"face_id"`
	EmoID   int64  `json:"emo_id"`
	MD5     string `json:"md5"`
	URL     string `json:"url"`
	Desc    string `json:"desc"`
	EmoPath string `json:"emo_path"`
}
