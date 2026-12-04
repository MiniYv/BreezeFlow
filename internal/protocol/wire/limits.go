package wire

const (
	DefaultMaxFrameBytes = 1 << 20
	MaxFrameBytesCap = 128 << 20
	HeaderBytes = 4
	BadFrameLimit = 32
)

func ClampMaxFrameBytes(v int) int {
	if v <= 0 {
		return DefaultMaxFrameBytes
	}
	if v > MaxFrameBytesCap {
		return MaxFrameBytesCap
	}
	return v
}
