package main

// types.go — data shapes shared by the napi engine, the atoms and the IPC
// layer.
//
// Field names mirror the JSON bridge.js produced, so a value that left as a JS
// object arrives as the same JSON on the Go side and the OneBot layer never
// notices the switch. No file in this package imports C outside the
// build-tagged primitives: napi handles are opaque uintptr values handed over
// by the C shell and never dereferenced in Go.

// NapiEnv is an opaque napi_env handle. It is only ever passed back to napi
// functions through the VTable; Go never reads through it.
type NapiEnv uintptr

// NapiValue is an opaque napi_value handle.
type NapiValue uintptr

// NapiStatus is napi_status. Zero is success; non-zero is an error code whose
// meaning matches the real napi_status enum.
type NapiStatus int32

// The status codes the engine surfaces. Values match napi_status.
const (
	NapiOK               NapiStatus = 0
	NapiGenericFailure   NapiStatus = 9
	NapiPendingException NapiStatus = 10
)

// Peer mirrors bridge.js peer(chatType, peerUid). guildId is always "" for the
// current build; it is kept so the shape matches the native call exactly.
type Peer struct {
	ChatType int    `json:"chatType"`
	PeerUID  string `json:"peerUid"`
	GuildID  string `json:"guildId"`
}

// NewPeer builds the peer object every message call takes.
func NewPeer(chatType int, peerUID string) Peer {
	return Peer{ChatType: chatType, PeerUID: peerUID, GuildID: ""}
}

// Chat kinds as QQ numbers them.
const (
	ChatPrivate = 1
	ChatGroup   = 2
)

// SelfInfo is the logged-in account identity bridge.js selfInfoCore returned.
// Uin is what stage 0 must prove round-trips; the rest come later with the
// profile detail call.
type SelfInfo struct {
	OK       bool   `json:"ok"`
	Uin      string `json:"uin"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	Err      string `json:"err,omitempty"`
}

// Element is one message element. QQ's shape is a flat object carrying exactly
// one element-type key; the Go side keeps them as maps so an unknown kind is
// never dropped. The keys below are the ones bridge.js built.
type Element map[string]any

// Element-type keys, matching bridge.js field names.
const (
	ElementText   = "textElement"
	ElementFace   = "faceElement"
	ElementPic    = "picElement"
	ElementMarket = "marketFaceElement"
	ElementPtt    = "pttElement"
	ElementVideo  = "videoElement"
	ElementFile   = "fileElement"
	ElementAt     = "atElement"
)

// TextElement is the only element shape used in stage 0; the rest arrive in
// stage 2 when the send atoms migrate.
type TextElement struct {
	Content string `json:"content"`
	AtType  int    `json:"atType"`
	AtUID   string `json:"atUid"`
	AtNTUID string `json:"atNtUid"`
}
