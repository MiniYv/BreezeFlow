package manager

// media_voice.go turns the client's voice payload into wav.
//
// QQ stores voice as a Silk variant that common decoders reject, so a consumer
// that tries to decode it fails. Silk itself is readable from Go, and a wav file
// is what every consumer wants, so the conversion happens once at archive time
// and the cached file is handed out instead of the raw payload.

import (
	"encoding/binary"
	"os"
	"path/filepath"

	silk "github.com/yoshino-s/silk-go"
)

// voiceMaxSeconds bounds conversion: a long recording decodes to megabytes of
// PCM, and a consumer would refuse it anyway.
const voiceMaxSeconds = 120

// silkVariantHeaders are the markers a Tencent payload may carry before SILK.
var silkVariantHeaders = [][]byte{[]byte("\x02#!SILK_V3"), []byte("\x03#!SILK_V3"), []byte("#!SILK_V3")}

// pcmToWav wraps PCM in a 16 bit mono wav container.
func pcmToWav(pcm []byte, rate int32) []byte {
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(rate)*2)
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)
	return out
}

// voiceWav converts one client payload to a cached wav and returns its path.
// An empty result means conversion was not possible and the caller should fall
// back to the payload it already has.
func (c *mediaCache) voiceWav(key, src string, seconds int64) string {
	if c == nil || key == "" || src == "" {
		return ""
	}
	if seconds > voiceMaxSeconds {
		return ""
	}
	wavKey := key + "-wav"
	if p, ok := c.Lookup(wavKey); ok {
		return p
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return ""
	}
	data := raw
	for _, h := range silkVariantHeaders {
		if len(data) >= len(h) && string(data[:len(h)]) == string(h) {
			if h[0] == 0x02 || h[0] == 0x03 {
				data = data[1:]
			}
			break
		}
	}
	pcm, err := silk.DecodePCM(data, silk.DecodeOptions{SampleRateHz: 24000})
	if err != nil || len(pcm) == 0 {
		return ""
	}
	dir := filepath.Join(c.root, "voice")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	dst := filepath.Join(dir, wavKey+".wav")
	if err := os.WriteFile(dst+".part", pcmToWav(pcm, 24000), 0o644); err != nil {
		return ""
	}
	if err := os.Rename(dst+".part", dst); err != nil {
		return ""
	}
	c.mu.Lock()
	c.index[wavKey] = dst
	c.dirty = true
	c.mu.Unlock()
	c.flush()
	return dst
}