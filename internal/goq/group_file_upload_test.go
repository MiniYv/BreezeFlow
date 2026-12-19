package main

import "testing"

func TestGroupFileUploadInitRequestShape(t *testing.T) {
	sha1Raw := []byte{1, 2, 3, 4}
	md5Raw := []byte{5, 6, 7, 8}
	body := buildGroupFileUploadInitBody(30001, "/docs", "a.bin", 4096, sha1Raw, md5Raw, 102)
	req := pbDecode(body)
	fileBytes, ok := req[1].([]byte)
	if !ok {
		t.Fatalf("group upload request missing file message: %#v", req)
	}
	file := pbDecode(fileBytes)
	if file[1] != uint64(30001) || file[2] != uint64(4) || file[3] != uint64(102) || file[4] != uint64(6) {
		t.Fatalf("group upload header fields = %#v", file)
	}
	if pbPBString(file[5]) != "/docs" || pbPBString(file[6]) != "a.bin" || pbPBString(file[7]) != "/a.bin" {
		t.Fatalf("group upload names = %#v", file)
	}
	if file[8] != uint64(4096) || file[15] != uint64(1) {
		t.Fatalf("group upload size/field15 = %#v", file)
	}
	if got := pbPBString(file[9]); got != string(sha1Raw) {
		t.Fatalf("fileSha1 = %x, want %x", got, sha1Raw)
	}
	if got := pbPBString(file[11]); got != string(md5Raw) {
		t.Fatalf("fileMd5 = %x, want %x", got, md5Raw)
	}
	env := pbDecode(buildOidbRequestEnvelope(0x6d6, 0, body, true))
	if env[1] != uint64(0x6d6) || env[12] != uint64(1) {
		t.Fatalf("group upload envelope header = %#v", env)
	}
	if _, hasSub := env[2]; hasSub {
		t.Fatalf("zero subCommand must be omitted from the envelope")
	}
	if b, _ := env[4].([]byte); string(b) != string(body) {
		t.Fatalf("envelope body mismatch")
	}
}

func TestPrivateFileUploadInitRequestShape(t *testing.T) {
	head := []byte{1, 1}
	sha1Raw := []byte{2, 2}
	md5Raw := []byte{3, 3}
	body := buildPrivateFileUploadInitBody("u_self", "u_peer", "b.bin", 8192, head, sha1Raw, md5Raw)
	m := pbDecode(body)
	if m[1] != uint64(1700) || m[2] != uint64(2) || m[101] != uint64(3) || m[102] != uint64(1) || m[200] != uint64(1) {
		t.Fatalf("private upload header fields = %#v", m)
	}
	upBytes, ok := m[14].([]byte)
	if !ok {
		t.Fatalf("private upload nested body missing")
	}
	up := pbDecode(upBytes)
	if pbPBString(up[10]) != "u_self" || pbPBString(up[20]) != "u_peer" || pbPBString(up[40]) != "b.bin" {
		t.Fatalf("private upload ids/name = %#v", up)
	}
	if up[30] != uint64(8192) || pbPBString(up[70]) != "/" {
		t.Fatalf("private upload size/path = %#v", up)
	}
	if pbPBString(up[50]) != string(head) || pbPBString(up[60]) != string(sha1Raw) || pbPBString(up[110]) != string(md5Raw) {
		t.Fatalf("private upload hashes = %#v", up)
	}
	env := pbDecode(buildOidbRequestEnvelope(0xe37, 1700, body, false))
	if env[1] != uint64(0xe37) || env[2] != uint64(1700) {
		t.Fatalf("private upload envelope = %#v", env)
	}
	if _, hasReserved := env[12]; hasReserved {
		t.Fatalf("private upload must not set reserved")
	}
}

func TestOidbCmdNameUppercase(t *testing.T) {
	if got := oidbCmdName(0x6d6, 0); got != "OidbSvcTrpcTcp.0x6D6_0" {
		t.Fatalf("group cmd = %q", got)
	}
	if got := oidbCmdName(0xe37, 1700); got != "OidbSvcTrpcTcp.0xE37_1700" {
		t.Fatalf("private cmd = %q", got)
	}
	if got := oidbCmdNameLower(0x6d6, 0); got != "OidbSvcTrpcTcp.0x6d6_0" {
		t.Fatalf("lower group cmd = %q", got)
	}
	if got := oidbCmdNameLower(0xe37, 1700); got != "OidbSvcTrpcTcp.0xe37_1700" {
		t.Fatalf("lower private cmd = %q", got)
	}
	if got := oidbWebCmdName(0x6d6, 0); got != "MQUpdateSvc_com_qq_ti.web.OidbSvc.0x6d6_0" {
		t.Fatalf("web group cmd = %q", got)
	}
	if got := oidbWebCmdName(0xdef, 1); got != "MQUpdateSvc_com_qq_ti.web.OidbSvc.0xdef_1" {
		t.Fatalf("web login-days cmd = %q", got)
	}
}

func TestOidbPackagingErrorDetection(t *testing.T) {
	for _, s := range []string{
		"sso OidbSvcTrpcTcp.0x6D6_0 result=145 [oidb] invalid pkg and decode req failed",
		"sso OidbSvcTrpcTcp.0x6d6_2 result=236 [oidb] cmd not found",
	} {
		if !isOidbPackagingError(s) {
			t.Fatalf("must be treated as packaging error: %s", s)
		}
	}
	if isOidbPackagingError("sso OidbSvcTrpcTcp.0x6D6_0 result=0 ok") {
		t.Fatalf("business success must not be retried")
	}
}

func TestOidbResultKind(t *testing.T) {
	if got := oidbResultKind(145); got != "decode-reject" {
		t.Fatalf("result 145 kind = %q, want decode-reject", got)
	}
	if got := oidbResultKind(0); got != "handler-reject" {
		t.Fatalf("result 0 kind = %q, want handler-reject", got)
	}
	if got := oidbResultKind(236); got != "handler-reject" {
		t.Fatalf("result 236 kind = %q, want handler-reject", got)
	}
}

func TestResolveOidbCmdNameNilNapiFallsBack(t *testing.T) {
	a := &groupAtom{}
	if got := a.resolveOidbCmdName(0x6d6, 0); got != "OidbSvcTrpcTcp.0x6d6_0" {
		t.Fatalf("nil-napi resolve = %q, want lowercase fallback", got)
	}
	if got := a.resolveOidbCmdName(0xe37, 1700); got != "OidbSvcTrpcTcp.0xe37_1700" {
		t.Fatalf("nil-napi resolve = %q, want lowercase fallback", got)
	}
}

func wrapOidbResponse(cmd, sub uint64, body []byte) []byte {
	env := pbUint(1, cmd)
	env = append(env, pbUint(2, sub)...)
	env = append(env, pbBytes(4, body)...)
	return env
}

func TestParseGroupFileUploadInitResponse(t *testing.T) {
	up := pbUint(1, 0)
	up = append(up, pbStr(2, "ok")...)
	up = append(up, pbStr(4, "127.0.0.1")...)
	up = append(up, pbStr(5, "dns.example")...)
	up = append(up, pbUint(6, 102)...)
	up = append(up, pbStr(7, "file-123")...)
	up = append(up, pbBytes(8, []byte{0xaa, 0xbb})...)
	up = append(up, pbBytes(9, []byte{0xcc})...)
	up = append(up, pbUint(14, 8080)...)
	body := pbBytes(1, up)
	raw := wrapOidbResponse(0x6d6, 0, body)
	out, err := parseGroupFileUploadInitResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if out["retCode"] != 0 || out["retMsg"] != "ok" || out["busId"] != 102 || out["fileId"] != "file-123" {
		t.Fatalf("parsed group upload = %#v", out)
	}
	if out["checkKey"] != "aabb" || out["fileKey"] != "cc" || out["uploadPort"] != 8080 {
		t.Fatalf("parsed group upload keys = %#v", out)
	}
	if out["uploadIp"] != "127.0.0.1" || out["serverDns"] != "dns.example" {
		t.Fatalf("parsed group upload hosts = %#v", out)
	}
}

func TestParseGroupFileUploadInitRejectsEnvelopeError(t *testing.T) {
	env := pbUint(1, 0x6d6)
	env = append(env, pbUint(2, 0)...)
	env = append(env, pbUint(3, 403)...)
	env = append(env, pbStr(5, "denied")...)
	if _, err := parseGroupFileUploadInitResponse(env); err == nil {
		t.Fatalf("non-zero OIDB error must fail")
	}
	if _, err := parseGroupFileUploadInitResponse(pbStr(2, "no-upload-field")); err == nil {
		t.Fatalf("malformed group upload response must fail")
	}
}

func TestParsePrivateFileUploadInitResponse(t *testing.T) {
	up := pbUint(10, 0)
	up = append(up, pbStr(20, "ok")...)
	up = append(up, pbUint(80, 9000)...)
	up = append(up, pbStr(90, "uuid-1")...)
	up = append(up, pbStr(200, "addon-1")...)
	body := pbBytes(14, up)
	raw := wrapOidbResponse(0xe37, 1700, body)
	out, err := parsePrivateFileUploadInitResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if out["retCode"] != 0 || out["uuid"] != "uuid-1" || out["fileId"] != "uuid-1" || out["fileAddon"] != "addon-1" {
		t.Fatalf("parsed private upload = %#v", out)
	}
	if out["uploadPort"] != 9000 {
		t.Fatalf("parsed private port = %#v", out)
	}
	if _, err := parsePrivateFileUploadInitResponse(pbBytes(1, []byte{1})); err == nil {
		t.Fatalf("missing field 14 must fail")
	}
}
