package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obrt/internal/msf/abi"
)

func buildMinimalPE64Fixture() []byte {
	const imgBase = uint64(0x140000000)
	b := make([]byte, 0x1000)
	copy(b[0:], "MZ")
	binary.LittleEndian.PutUint32(b[0x3C:], 0x80)
	copy(b[0x80:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(b[0x84:], 0x8664)
	binary.LittleEndian.PutUint16(b[0x86:], 4)
	binary.LittleEndian.PutUint16(b[0x94:], 0xF0)
	binary.LittleEndian.PutUint16(b[0x98:], 0x20B)
	binary.LittleEndian.PutUint64(b[0xB0:], imgBase)
	binary.LittleEndian.PutUint32(b[0xB8:], 0x1000)
	binary.LittleEndian.PutUint32(b[0xBC:], 0x200)
	binary.LittleEndian.PutUint32(b[0xD0:], 0x5000)
	binary.LittleEndian.PutUint32(b[0x104:], 16)
	binary.LittleEndian.PutUint32(b[0x120:], 0x4000)
	binary.LittleEndian.PutUint32(b[0x124:], 12)

	secs := []struct {
		name           string
		va, raw, flags uint32
	}{
		{".text", 0x1000, 0x400, 0x60000020},
		{".rdata", 0x2000, 0x600, 0x40000040},
		{".data", 0x3000, 0x800, 0xC0000040},
		{".pdata", 0x4000, 0xA00, 0x40000040},
	}
	for i, s := range secs {
		o := 0x188 + i*40
		copy(b[o:], s.name)
		binary.LittleEndian.PutUint32(b[o+8:], 0x200)
		binary.LittleEndian.PutUint32(b[o+12:], s.va)
		binary.LittleEndian.PutUint32(b[o+16:], 0x200)
		binary.LittleEndian.PutUint32(b[o+20:], s.raw)
		binary.LittleEndian.PutUint32(b[o+36:], s.flags)
	}

	copy(b[0x680:], abi.DefaultCoreSendLog+"\x00")
	copy(b[0x6C0:], "QQAppId/537403723\x00")
	copy(b[0x810:], abi.DefaultPERTTICore+"\x00")
	// COL at RVA 0x2000 (offset=0x10)
	binary.LittleEndian.PutUint32(b[0x600:], 1)
	binary.LittleEndian.PutUint32(b[0x604:], 0x10)
	binary.LittleEndian.PutUint32(b[0x60C:], 0x3000)
	binary.LittleEndian.PutUint32(b[0x614:], 0x2000)
	binary.LittleEndian.PutUint64(b[0x640:], imgBase+0x2000)
	// LEA RAX, [RIP + disp] -> 0x2080
	b[0x410] = 0x48
	b[0x411] = 0x8D
	b[0x412] = 0x05
	binary.LittleEndian.PutUint32(b[0x413:], uint32(int32(0x2080-0x1017)))
	// .pdata [0x1000, 0x1040)
	binary.LittleEndian.PutUint32(b[0xA00:], 0x1000)
	binary.LittleEndian.PutUint32(b[0xA04:], 0x1040)
	return b
}

func TestCLIJSONAndTextAndCompatOverride(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "wrapper.node")
	raw := buildMinimalPE64Fixture()
	if err := os.WriteFile(binPath, raw, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	sha := abi.ComputeSHA256(raw)

	compatJSON := fmt.Sprintf(`{
  "schema_version": 1,
  "entries": [
    {
      "platform": "win-x64",
      "qq_version_range": "=9.9.37-54395",
      "tier": "verified",
      "msf_modes": ["core"],
      "wrapper_sha256": [%q],
      "anchors": {
        "core_send_log": "SendSSORequest cmd={} req_size={}",
        "rtti_core": ".?AVMSFCoreService@nt@@"
      },
      "abi": {
        "api_offset_hint": 16,
        "uin_offset": 520,
        "stl_abi": 3,
        "send_abi": 3
      }
    }
  ]
}`, sha)
	compatPath := filepath.Join(dir, "qq.json")
	if err := os.WriteFile(compatPath, []byte(compatJSON), 0o600); err != nil {
		t.Fatalf("write compat: %v", err)
	}

	// 1. JSON output determinism & content verification.
	var out1, err1 bytes.Buffer
	code := run([]string{"-file", binPath, "-compat", compatPath, "-qq-version", "9.9.37-54395", "-json"}, &out1, &err1)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, err1.String())
	}
	var out2, err2 bytes.Buffer
	code = run([]string{"-file", binPath, "-compat", compatPath, "-qq-version", "9.9.37-54395", "-json"}, &out2, &err2)
	if code != 0 || out1.String() != out2.String() {
		t.Fatalf("expected deterministic JSON output across runs")
	}

	var parsed jsonReport
	if err := json.Unmarshal(out1.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out1.String())
	}
	if parsed.Platform != abi.PlatformWinX64 || parsed.SHA256 != sha {
		t.Fatalf("unexpected platform/sha: %s / %s", parsed.Platform, parsed.SHA256)
	}
	if parsed.QQAppID != "537403723" || parsed.QUA != "V1_WIN_NQ_9.9.37_54395_GW_B" {
		t.Fatalf("unexpected appid/qua: %q / %q", parsed.QQAppID, parsed.QUA)
	}
	if !parsed.Compat.Allowed || parsed.Compat.Tier != abi.TierVerified || parsed.Compat.ABI == nil {
		t.Fatalf("unexpected compat decision: %+v", parsed.Compat)
	}
	if parsed.Symbols.CoreAPIVTable != "0x2048" || parsed.Symbols.CoreSendFunc != "0x1000" {
		t.Fatalf("unexpected discovered symbols: %+v", parsed.Symbols)
	}

	// 2. Human-readable text output using embedded manifest.
	var txtOut, txtErr bytes.Buffer
	code = run([]string{"-file", binPath, "-qq-version", "9.9.37-54395"}, &txtOut, &txtErr)
	if code != 0 {
		t.Fatalf("text mode failed: code=%d stderr=%s", code, txtErr.String())
	}
	for _, want := range []string{"platform: win-x64", "sha256: " + sha, "qq_app_id: 537403723", "qua: V1_WIN_NQ_9.9.37_54395_GW_B", "0x2048", "0x1000"} {
		if !strings.Contains(txtOut.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, txtOut.String())
		}
	}

	// 3. Error exit codes.
	var sinkOut, sinkErr bytes.Buffer
	if c := run([]string{}, &sinkOut, &sinkErr); c != 2 {
		t.Errorf("missing -file: expected exit 2, got %d", c)
	}
	if c := run([]string{"-file", filepath.Join(dir, "missing.node")}, &sinkOut, &sinkErr); c != 1 {
		t.Errorf("missing file: expected exit 1, got %d", c)
	}
	badBin := filepath.Join(dir, "bad.bin")
	_ = os.WriteFile(badBin, []byte("BAD"), 0o600)
	if c := run([]string{"-file", badBin}, &sinkOut, &sinkErr); c != 1 {
		t.Errorf("corrupt binary: expected exit 1, got %d", c)
	}
	badCompat := filepath.Join(dir, "bad-compat.json")
	_ = os.WriteFile(badCompat, []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":"=9.9.37","tier":"verified","msf_modes":["core"],"anchors":{"send_rva":"0x10"}}]}`), 0o600)
	if c := run([]string{"-file", binPath, "-compat", badCompat}, &sinkOut, &sinkErr); c != 1 {
		t.Errorf("invalid compat manifest: expected exit 1, got %d", c)
	}

	// 4. Without -qq-version and without QQAppId in wrapper.node: auto-backfill QUA via SHA-256
	// and discover QQAppId from sibling major.node.
	sibDir := t.TempDir()
	sibBin := filepath.Join(sibDir, "wrapper.node")
	rawNoAppID := buildMinimalPE64Fixture()
	copy(rawNoAppID[0x6C0:], "NoAppIdMarkerHere\x00")
	if err := os.WriteFile(sibBin, rawNoAppID, 0o600); err != nil {
		t.Fatalf("write wrapper.node without appid: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sibDir, "major.node"), []byte("header\x00QQAppId/537410808\x00end"), 0o600); err != nil {
		t.Fatalf("write major.node: %v", err)
	}
	sibSHA := abi.ComputeSHA256(rawNoAppID)
	sibCompat := filepath.Join(sibDir, "qq.json")
	sibCompatJSON := fmt.Sprintf(`{
  "schema_version": 1,
  "entries": [
    {
      "platform": "win-x64",
      "qq_version_range": "=9.9.38-55723",
      "tier": "experimental",
      "msf_modes": ["core"],
      "wrapper_sha256": [%q],
      "anchors": {
        "core_send_log": "SendSSORequest cmd={} req_size={}",
        "rtti_core": ".?AVMSFCoreService@nt@@"
      }
    }
  ]
}`, sibSHA)
	if err := os.WriteFile(sibCompat, []byte(sibCompatJSON), 0o600); err != nil {
		t.Fatalf("write sibling compat: %v", err)
	}
	var sibOut, sibErr bytes.Buffer
	if c := run([]string{"-file", sibBin, "-compat", sibCompat, "-json"}, &sibOut, &sibErr); c != 0 {
		t.Fatalf("sibling probe failed: code=%d stderr=%s", c, sibErr.String())
	}
	var sibRep jsonReport
	if err := json.Unmarshal(sibOut.Bytes(), &sibRep); err != nil {
		t.Fatalf("unmarshal sibling report: %v", err)
	}
	if sibRep.QQAppID != "537410808" {
		t.Fatalf("expected qq_app_id=537410808 from major.node, got %q", sibRep.QQAppID)
	}
	if sibRep.QUA != "V1_WIN_NQ_9.9.38_55723_GW_B" {
		t.Fatalf("expected auto-backfilled qua=V1_WIN_NQ_9.9.38_55723_GW_B, got %q", sibRep.QUA)
	}
}
