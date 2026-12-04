package obs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenFileSinkRotatesPreviousDayAfterRestart(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "obrtd.log")
	old := []byte("yesterday\n")
	if err := os.WriteFile(active, old, 0o600); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().AddDate(0, 0, -1)
	if err := os.Chtimes(active, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "obrtd-"+yesterday.Format("2006-01-02")+".log")
	if err := os.WriteFile(archive, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}

	sink, err := openFileSink(active)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.close()

	archived := filepath.Join(dir, "obrtd-"+yesterday.Format("2006-01-02")+"-001.log")
	got, err := os.ReadFile(archived)
	if err != nil {
		t.Fatalf("previous log not archived: %v", err)
	}
	if string(got) != string(old) {
		t.Fatalf("archived content = %q, want %q", got, old)
	}
	sink.write("today\n")
	got, err = os.ReadFile(active)
	if err != nil || string(got) != "today\n" {
		t.Fatalf("new active log = %q, err=%v", got, err)
	}
}
