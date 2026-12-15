package main

import (
	"testing"
)

func TestPrivateFileRequestEnvFields(t *testing.T) {
	env := pbDecode(buildPrivateFileRequestEnv("self-uid", "file-uuid", "file-hash"))
	if env[1] != uint64(0xe37) || env[2] != uint64(1200) {
		t.Fatalf("envelope header = %v/%v, want 0xe37/1200", env[1], env[2])
	}
	body, ok := env[4].([]byte)
	if !ok {
		t.Fatalf("envelope body missing")
	}
	m := pbDecode(body)
	if m[1] != uint64(1200) || m[2] != uint64(1) || m[101] != uint64(3) || m[102] != uint64(103) || m[200] != uint64(1) {
		t.Fatalf("body header fields = %#v", m)
	}
	if got := pbPBString(m[99999]); got != string([]byte{0xc0, 0x85, 0x2c, 0x01}) {
		t.Fatalf("field99999 = %x", got)
	}
	innerBytes, ok := m[14].([]byte)
	if !ok {
		t.Fatalf("missing inner body field 14")
	}
	inner := pbDecode(innerBytes)
	if pbPBString(inner[10]) != "self-uid" || pbPBString(inner[20]) != "file-uuid" ||
		inner[30] != uint64(2) || pbPBString(inner[60]) != "file-hash" {
		t.Fatalf("inner fields = %#v", inner)
	}
	if _, exists := inner[601]; !exists {
		t.Fatalf("inner t2 field 601 must be encoded")
	}
}

func TestParsePrivateFileURL(t *testing.T) {
	result := pbStr(20, "dl.example")
	result = append(result, pbUint(40, 8080)...)
	result = append(result, pbStr(50, "/path/to/file")...)
	inner := pbBytes(30, result)
	body := pbBytes(14, inner)
	env := pbUint(1, 0xe37)
	env = append(env, pbUint(2, 1200)...)
	env = append(env, pbBytes(4, body)...)

	url, err := parsePrivateFileURL(env)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if want := "http://dl.example:8080/path/to/file&isthumb=0"; url != want {
		t.Fatalf("url = %q, want %q", url, want)
	}
}

func TestParsePrivateFileURLRawBodyAndErrors(t *testing.T) {
	// Some native wrappers strip the envelope; the parser accepts a bare body.
	result := pbStr(20, "host")
	result = append(result, pbUint(40, 80)...)
	result = append(result, pbStr(50, "/u")...)
	body := pbBytes(14, pbBytes(30, result))
	url, err := parsePrivateFileURL(body)
	if err != nil || url != "http://host:80/u&isthumb=0" {
		t.Fatalf("raw body url=%q err=%v", url, err)
	}
	env := pbUint(1, 0xe37)
	env = append(env, pbUint(2, 1200)...)
	env = append(env, pbUint(3, 5)...)
	env = append(env, pbStr(5, "denied")...)
	env = append(env, pbBytes(4, body)...)
	if _, err := parsePrivateFileURL(env); err == nil {
		t.Fatalf("non-zero envelope code must fail")
	}
	if _, err := parsePrivateFileURL(pbBytes(14, []byte{})); err == nil {
		t.Fatalf("missing result fields must fail")
	}
}
