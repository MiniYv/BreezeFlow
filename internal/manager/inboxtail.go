package manager

// inboxtail.go reads the record file the JS listener appends to.
//

import (
	"bytes"
	"os"

	"obrt/internal/host/qq"
)

// inboxTail follows a file that another process appends to.
type inboxTail struct {
	path string
	f    *os.File
	off  int64
	rest []byte // partial line carried between reads
}

// openInboxTail truncates an oversized file and starts reading at its end.
func openInboxTail(path string) (*inboxTail, error) {
	if st, err := os.Stat(path); err == nil && st.Size() > qq.InboxRotateBytes {
		// Truncating while QQ holds an append descriptor is safe on Windows as
		// long as the file is opened with shared write access; the listener keeps
		// writing and the size simply starts again from zero.
		if f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
			f.Close()
		}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	off, err := f.Seek(0, 2)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &inboxTail{path: path, f: f, off: off}, nil
}

// read returns the records appended since the previous call.
func (t *inboxTail) read() ([]qq.RawEvent, error) {
	fi, err := t.f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() < t.off {
		// The file was truncated by whoever wrote it: restart from the beginning.
		t.off = 0
		t.rest = nil
		if _, err := t.f.Seek(0, 0); err != nil {
			return nil, err
		}
	}
	if fi.Size() == t.off {
		return nil, nil
	}
	buf := make([]byte, fi.Size()-t.off)
	n, err := t.f.Read(buf)
	if err != nil {
		return nil, err
	}
	t.off += int64(n)
	data := append(t.rest, buf[:n]...)
	t.rest = nil

	var out []qq.RawEvent
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := data[:i]
		data = data[i+1:]
		if ev, ok := qq.ParseInboxLine(line); ok {
			out = append(out, ev)
		}
	}
	// A trailing fragment is kept: the writer may be mid-line.
	if len(data) > 0 && len(data) < 1<<20 {
		t.rest = append([]byte(nil), data...)
	}
	return out, nil
}

func (t *inboxTail) close() error { return t.f.Close() }
