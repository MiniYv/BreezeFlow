package qq

// RawEvent is one listener dispatch, exactly as QQ produced it through the
// goq IPC event stream.
type RawEvent struct {
	// Name is the callback QQ called, e.g. "onRecvMsg".
	Name string
	// Payload is the serialised argument list.
	Payload []byte
}
