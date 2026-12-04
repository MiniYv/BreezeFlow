package qq

// mediaconv_test.go covers the offline paths: binary location and the
// named-missing-binary failure semantics. No QQ process or real encoder runs.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaBinDirEnvOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BREEZEFLOW_MEDIA_BIN", dir)
	got, err := mediaBinDir()
	if err != nil || got != dir {
		t.Fatalf("env override: got %q err %v", got, err)
	}
	t.Setenv("BREEZEFLOW_MEDIA_BIN", filepath.Join(dir, "nope"))
	if _, err := mediaBinDir(); err == nil {
		t.Fatal("missing dir must fail")
	}
	os.Unsetenv("BREEZEFLOW_MEDIA_BIN")
}

func TestFindBinMissingIsNamedError(t *testing.T) {
	t.Setenv("BREEZEFLOW_MEDIA_BIN", t.TempDir())
	_, err := findBin("ffmpeg")
	if err == nil || !strings.Contains(err.Error(), "BREEZEFLOW_MEDIA_BIN") {
		t.Fatalf("want named media-bin error, got %v", err)
	}
}

func TestRecordFailsOnBadAudio(t *testing.T) {
	t.Setenv("BREEZEFLOW_MEDIA_BIN", t.TempDir())
	src := filepath.Join(t.TempDir(), "a.wav")
	// 11 bytes: odd length, so silk encoding rejects it deterministically even
	// though the encoder is now a Go library and needs no external binary.
	if err := os.WriteFile(src, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newBuilderService()
	_, err := s.BuildElements([]OutElement{{Type: "record", File: src}}, nil)
	if err == nil {
		t.Fatal("record with garbage audio must fail")
	}
	if !strings.Contains(err.Error(), "record") {
		t.Fatalf("error must name the segment: %v", err)
	}
}

func TestVideoFailsWithoutMediaBins(t *testing.T) {
	t.Setenv("BREEZEFLOW_MEDIA_BIN", t.TempDir())
	src := filepath.Join(t.TempDir(), "a.mp4")
	if err := os.WriteFile(src, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newBuilderService()
	_, err := s.BuildElements([]OutElement{{Type: "video", File: src}}, nil)
	if err == nil || !strings.Contains(err.Error(), "media bin") {
		t.Fatalf("video without bins must fail with media-bin error: %v", err)
	}
}
