package qq

// mediaconv.go — ffmpeg / silk encoder wrappers behind record and video sends.
// Binaries are located at runtime: env BREEZEFLOW_MEDIA_BIN, then <exe>/tools,
// then the process PATH, so a system ffmpeg works without shipping one.
// A missing binary is a named error, never a panic or a silent skip.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	silklib "github.com/yoshino-s/silk-go"
)

// silkHeaderV3 is the byte prefix Tencent voice files carry. The encoder
// itself emits raw silk, so the header is added here when it is missing.
const silkHeaderV3 = "\x02#!SILK_V3"

// silkRate is the sample rate the pcm bridge between ffmpeg and the encoder
// runs at; the silk duration derives from its pcm byte count. It must match the
// rate the encoder assumes (silk-go defaults to 24 kHz), or the audio is played
// 1.5x too fast and sounds broken.
const silkRate = 24000

// silkBitrate is the target voice bitrate. The encoder's own default lands near
// 6 kbps, which is audible garbage; 24 kbps matches normal QQ voice messages.
const silkBitrate = 24000

// mediaBinDir resolves the directory that holds ffmpeg and the silk encoder.
func mediaBinDir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("BREEZEFLOW_MEDIA_BIN")); d != "" {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			return "", fmt.Errorf("BREEZEFLOW_MEDIA_BIN=%s is not a directory", d)
		}
		return d, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "tools", "ffmpeg"), nil
}

// findBin locates one helper binary, appending .exe on Windows.
func findBin(name string) (string, error) {
	dir, err := mediaBinDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		p += ".exe"
	}
	if _, err := os.Stat(p); err != nil {
		// A system install (apt ffmpeg) is the normal case; only a package that
		// ships its own binaries needs the directory form.
		if lp, lerr := exec.LookPath(name); lerr == nil {
			return lp, nil
		}
		return "", fmt.Errorf("media bin %s not found in %s or PATH (set BREEZEFLOW_MEDIA_BIN)", name, dir)
	}
	return p, nil
}

// runBin executes a helper binary with a bounded lifetime.
func runBin(ctx context.Context, path string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, path, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s failed: %w: %s", filepath.Base(path), err,
			strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

// audioToSilk converts a pcm/wav/mp3 audio file into a tencent silk file.
// Pure Go: the decode step uses go-mp3/wav readers where possible and the
// silk encoding is handled by the youthlin/silk library — no external
// binaries, no python, no cgo.
func audioToSilk(ctx context.Context, src string) (string, int64, error) {
	f, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	var header [10]byte
	n, _ := f.Read(header[:])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	if bytes.HasPrefix(header[:n], []byte(silkHeaderV3)) || bytes.HasPrefix(header[:n], []byte("#!SILK_V3")) {
		data, err := io.ReadAll(f)
		if err != nil {
			return "", 0, err
		}
		decoded, err := silklib.DecodePCM(data, silklib.DecodeOptions{SampleRateHz: silkRate})
		if err != nil {
			return "", 0, fmt.Errorf("validate silk: %w", err)
		}
		if len(decoded) == 0 {
			return "", 0, fmt.Errorf("silk contains no audio samples")
		}
		duration := (int64(len(decoded)) + silkRate*2 - 1) / (silkRate * 2)
		if bytes.HasPrefix(data, []byte(silkHeaderV3)) {
			return src, duration, nil
		}
		path := src + ".tencent.silk"
		if err := os.WriteFile(path, append([]byte{2}, data...), 0o644); err != nil {
			return "", 0, err
		}
		return path, duration, nil
	}

	// youthlin/silk.Encode accepts a reader of pcm (16k mono s16le) or wav.
	// For compressed sources (mp3 etc.) we still need ffmpeg to decode into
	// pcm first — decoding compressed formats in pure Go is out of scope.
	ext := strings.ToLower(filepath.Ext(src))
	var reader io.Reader = f
	pcm := src + ".s16le.pcm"
	defer os.Remove(pcm)

	if ext != ".pcm" && ext != ".wav" {
		ffmpeg, ferr := findBin("ffmpeg")
		if ferr != nil {
			return "", 0, ferr
		}
		if _, err := runBin(ctx, ffmpeg, "-y", "-i", src, "-ar", strconv.Itoa(silkRate),
			"-ac", "1", "-f", "s16le", pcm); err != nil {
			return "", 0, err
		}
		pf, perr := os.Open(pcm)
		if perr != nil {
			return "", 0, perr
		}
		defer pf.Close()
		reader = pf
	}

	// silk-go works on raw pcm bytes: read the decode output and encode.
	pcmBytes, perr := io.ReadAll(reader)
	if perr != nil {
		return "", 0, perr
	}
	// ComplexityLow: measured 13.3s -> 4.8s for 224s of audio; rate and bitrate unchanged.
	opts := silklib.EncodeOptions{SampleRateHz: silkRate, TargetBitrateBps: silkBitrate, Complexity: silklib.ComplexityLow}
	encoded, encErr := silklib.EncodePCM(pcmBytes, opts)
	if encErr != nil {
		return "", 0, fmt.Errorf("silk encode: %w", encErr)
	}
	// The encoder emits its own "#!SILK_V3" header; tencent expects a single
	// 0x02 byte in front of it. Two stacked headers crash QQ's sendMsg.
	if len(encoded) > 10 && bytes.HasPrefix(encoded, []byte("#!SILK")) {
		encoded = encoded[9:] // strip the bare "#!SILK_V3" (9 bytes)
	}
	encoded = append([]byte(silkHeaderV3), encoded...)

	silk := src + ".silk"
	st, serr := os.Stat(src)
	if serr != nil {
		return "", 0, serr
	}
	// Duration estimate: silk is 16k mono; approximate from the source size
	// for uncompressed input, or use the pcm size when we transcoded.
	dur := int64(0)
	if ext == ".pcm" || ext == ".wav" {
		dur = st.Size() / int64(silkRate*2)
	} else if pst, perr := os.Stat(pcm); perr == nil {
		dur = pst.Size() / int64(silkRate*2)
	}
	if err := os.WriteFile(silk, encoded, 0o644); err != nil {
		return "", 0, err
	}
	return silk, dur, nil
}

// VideoMeta carries what a videoElement needs from one probe pass.
type VideoMeta struct {
	DurationMS int64
	Width      int64
	Height     int64
	ThumbPath  string
}

// probeVideo extracts duration, dimensions and a first-frame thumbnail via
// ffprobe + ffmpeg.
func probeVideo(ctx context.Context, src string) (*VideoMeta, error) {
	ffprobe, err := findBin("ffprobe")
	if err != nil {
		return nil, err
	}
	out, err := runBin(ctx, ffprobe, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", src)
	if err != nil {
		return nil, err
	}
	meta := &VideoMeta{}
	var probe struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int64  `json:"width"`
			Height    int64  `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal([]byte(out), &probe); err != nil {
		return nil, fmt.Errorf("ffprobe output: %w", err)
	}
	for _, st := range probe.Streams {
		if st.CodecType == "video" && st.Width > 0 {
			meta.Width, meta.Height = st.Width, st.Height
			break
		}
	}
	if f, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil {
		meta.DurationMS = int64(f * 1000)
	}
	ffmpeg, err := findBin("ffmpeg")
	if err != nil {
		return nil, err
	}
	meta.ThumbPath = src + ".thumb.jpg"
	if _, err := runBin(ctx, ffmpeg, "-y", "-i", src, "-frames:v", "1",
		"-vf", "scale=480:-2", "-q:v", "5", meta.ThumbPath); err != nil {
		return nil, err
	}
	return meta, nil
}

// runShell executes a shell command with a bounded lifetime, mirroring runBin.
func runShell(ctx context.Context, cmdline string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	var sh string
	if runtime.GOOS == "windows" {
		sh = "cmd"
		cmdline = "/C " + cmdline
	} else {
		sh = "bash"
		cmdline = "-c " + `"` + strings.ReplaceAll(cmdline, `"`, `\"`) + `"`
	}
	cmd := exec.CommandContext(c, sh, cmdline)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), err
	}
	return out.String(), nil
}
