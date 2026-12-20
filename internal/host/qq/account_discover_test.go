package qq

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const loginEncSample = `{
  "account": "100001",
  "loginList": [
    {"uin": "100001", "nickname": "alpha", "facePath": "/p/1.png", "isAutoLogin": true, "isUserLogin": true},
    {"uin": "200002", "nickname": "beta", "facePath": "/p/2.png", "isAutoLogin": false, "isUserLogin": true}
  ]
}`

func writeLoginEnc(t *testing.T, profileDir, content string) {
	t.Helper()
	dir := filepath.Join(profileDir, "auth")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "login.enc"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestParseLoginFileSuccess(t *testing.T) {
	f, err := ParseLoginFile([]byte(loginEncSample))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if f.Account != "100001" || len(f.LoginList) != 2 {
		t.Fatalf("login file = %+v", f)
	}
	if f.LoginList[0].Nickname != "alpha" || !f.LoginList[0].IsAutoLogin || !f.LoginList[0].IsUserLogin {
		t.Fatalf("first entry = %+v", f.LoginList[0])
	}
	if f.LoginList[1].UIN != "200002" || f.LoginList[1].IsAutoLogin {
		t.Fatalf("second entry = %+v", f.LoginList[1])
	}
	acc, ok := f.Current()
	if !ok || acc.UIN != "100001" || acc.Nickname != "alpha" {
		t.Fatalf("current = %+v ok=%v", acc, ok)
	}
}

func TestParseLoginFileCorrupt(t *testing.T) {
	if _, err := ParseLoginFile([]byte("{oops")); err == nil {
		t.Fatal("corrupt login.enc accepted")
	}
}

func TestDiscoverAccountMissing(t *testing.T) {
	_, err := DiscoverAccount(filepath.Join(t.TempDir(), "none"))
	if !errors.Is(err, ErrNoAccount) {
		t.Fatalf("err = %v, want ErrNoAccount", err)
	}
}

func TestDiscoverAccountCorrupt(t *testing.T) {
	dir := t.TempDir()
	writeLoginEnc(t, dir, "{oops")
	_, err := DiscoverAccount(dir)
	if !errors.Is(err, ErrNoAccount) {
		t.Fatalf("err = %v, want ErrNoAccount", err)
	}
}

func TestDiscoverAccountEmptyList(t *testing.T) {
	dir := t.TempDir()
	writeLoginEnc(t, dir, `{"account": "100001", "loginList": []}`)
	_, err := DiscoverAccount(dir)
	if !errors.Is(err, ErrNoAccount) {
		t.Fatalf("err = %v, want ErrNoAccount", err)
	}
}

func TestDiscoverAccountCurrent(t *testing.T) {
	dir := t.TempDir()
	writeLoginEnc(t, dir, loginEncSample)
	acc, err := DiscoverAccount(dir)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if acc.UIN != "100001" || acc.Nickname != "alpha" {
		t.Fatalf("account = %+v", acc)
	}
}

func TestDiscoverAccountFallsBackToFirstWhenZero(t *testing.T) {
	dir := t.TempDir()
	writeLoginEnc(t, dir, `{"account": "0", "loginList": [{"uin": "999999999", "nickname": "fallback"}]}`)
	acc, err := DiscoverAccount(dir)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if acc.UIN != "999999999" || acc.Nickname != "fallback" {
		t.Fatalf("account = %+v", acc)
	}
}

func TestExtractUserDataDir(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"qq.exe", "--user-data-dir=C:\\prof\\qq"}, `C:\prof\qq`},
		{[]string{"qq.exe", "--user-data-dir", "/opt/qq-profile"}, "/opt/qq-profile"},
		{[]string{"qq.exe", `--user-data-dir="/tmp/with space"`}, "/tmp/with space"},
		{[]string{"qq.exe", "--no-sandbox"}, ""},
		{[]string{"qq.exe", "--user-data-dir"}, ""},
	}
	for _, c := range cases {
		if got := ExtractUserDataDir(c.args); got != c.want {
			t.Fatalf("ExtractUserDataDir(%v) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestResolveProfileDir(t *testing.T) {
	self := []string{"qq.exe"}
	child := []string{"renderer", "--user-data-dir=C:\\prof\\child"}
	both := [][]string{child}
	if got := ResolveProfileDir(self, both); got != `C:\prof\child` {
		t.Fatalf("child dir = %q", got)
	}
	if got := ResolveProfileDir([]string{"qq.exe", "--user-data-dir=C:\\prof\\main"}, both); got != `C:\prof\main` {
		t.Fatalf("main dir = %q", got)
	}
	// No arg anywhere: platform default wins.
	if got := ResolveProfileDir([]string{"qq.exe"}, nil); got != DefaultProfileDir() {
		t.Fatalf("default dir = %q, want %q", got, DefaultProfileDir())
	}
}

func TestDefaultProfileDirPlatform(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", `C:\fake`)
		if got := DefaultProfileDir(); got != `C:\fake\QQ` {
			t.Fatalf("windows default = %q", got)
		}
	case "linux":
		t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
		if got := DefaultProfileDir(); got != filepath.Join("/tmp/xdg", "QQ") {
			t.Fatalf("xdg default = %q", got)
		}
	}
}

func TestMainProcessAndChildrenMapping(t *testing.T) {
	procs := []ProcessInfo{
		{PID: 10, ParentPID: 0},
		{PID: 11, ParentPID: 10},
		{PID: 12, ParentPID: 10},
		{PID: 13, ParentPID: 11},
	}
	main, ok := MainProcessInfo(procs)
	if !ok || main.PID != 10 {
		t.Fatalf("main = %+v ok=%v", main, ok)
	}
	kids := ChildrenOf(procs, 10)
	if len(kids) != 2 || kids[0].PID != 11 || kids[1].PID != 12 {
		t.Fatalf("children = %+v", kids)
	}
	got, byParent, ok := MapMainToChildren(procs)
	if !ok || got.PID != 10 || len(byParent[10]) != 2 || len(byParent[11]) != 1 {
		t.Fatalf("map = %+v %+v ok=%v", got, byParent, ok)
	}
	if _, ok := MainProcessInfo(nil); ok {
		t.Fatal("empty process list must not yield a main process")
	}
}
