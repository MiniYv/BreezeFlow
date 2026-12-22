package obs

import (
	"os"
	"strings"
	"testing"
)

func TestRedactPipe(t *testing.T) {
	if got := RedactPipe(""); got != "pipe#unknown" {
		t.Fatalf("empty pipe = %q, want pipe#unknown", got)
	}
	name := `\\.\pipe\breezeflow.32732.a1b2c3`
	got := RedactPipe(name)
	if !strings.HasPrefix(got, "pipe#") {
		t.Fatalf("missing prefix: %q", got)
	}
	if len(got) != len("pipe#")+8 {
		t.Fatalf("hash tail length = %d, want 8: %q", len(got)-len("pipe#"), got)
	}
	if strings.Contains(got, "breezeflow") {
		t.Fatalf("original pipe name leaked: %q", got)
	}
	if got != RedactPipe(name) {
		t.Fatalf("RedactPipe must be deterministic: %q vs %q", got, RedactPipe(name))
	}
	if RedactPipe(name) == RedactPipe(name+"x") {
		t.Fatalf("distinct inputs should hash differently")
	}
}

func TestRedactPath(t *testing.T) {
	cases := map[string]string{
		"": "",
		strings.Join([]string{"profiles", "qq-profile-2"}, string(os.PathSeparator)): "qq-profile-2",
		"/var/log/obrt/instance.log": "instance.log",
		"qq-profile-2":               "qq-profile-2",
		"/var/log/obrt/":             "obrt",
	}
	for in, want := range cases {
		if got := RedactPath(in); got != want {
			t.Fatalf("RedactPath(%q) = %q, want %q", in, got, want)
		}
	}
}
