package qq

import (
	"bytes"
	"context"
	silklib "github.com/yoshino-s/silk-go"
	"os"
	"path/filepath"
	"testing"
)

func TestAudioToSilkPreservesEncodedInput(t *testing.T) {
	encoded, err := silklib.EncodePCM(make([]byte, silkRate*2), silklib.EncodeOptions{SampleRateHz: silkRate, TargetBitrateBps: silkBitrate, TencentCompat: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(encoded, []byte(silkHeaderV3)) {
		t.Fatal("encoder did not produce Tencent header")
	}
	dir := t.TempDir()
	for _, bare := range []bool{false, true} {
		data := encoded
		name := "encoded.silk"
		if bare {
			data = encoded[1:]
			name = "bare.silk"
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		got, duration, err := audioToSilk(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := os.ReadFile(got)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, encoded) || duration != 1 {
			t.Fatalf("changed bitstream or duration: %s duration=%d", got, duration)
		}
		if !bare && got != path {
			t.Fatal("Tencent SILK must not be rewritten")
		}
	}
}

func TestAudioToSilkRejectsTruncatedEncodedInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.silk")
	if err := os.WriteFile(path, []byte(silkHeaderV3), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := audioToSilk(context.Background(), path); err == nil {
		t.Fatal("header-only SILK accepted")
	}
}
