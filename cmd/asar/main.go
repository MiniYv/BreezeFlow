// Command asar unpacks and repacks an Electron asar archive.
//
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	_ "obrt/internal/winconsole"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// fileEntry mirrors one node in the header json.
type fileEntry struct {
	Size      int64                 `json:"size"`
	Offset    string                `json:"offset,omitempty"`
	Unpacked  bool                  `json:"unpacked,omitempty"`
	Integrity *integrity            `json:"integrity,omitempty"`
	Files     map[string]*fileEntry `json:"files,omitempty"`
	Link      string                `json:"link,omitempty"`
}

type integrity struct {
	Algorithm string   `json:"algorithm"`
	Hash      string   `json:"hash"`
	BlockSize int      `json:"blockSize"`
	Blocks    []string `json:"blocks"`
}

type header struct {
	Files map[string]*fileEntry `json:"files"`
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: asar unpack <archive> <dir> | asar pack <dir> <archive>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "unpack":
		if err := unpack(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "unpack:", err)
			os.Exit(1)
		}
	case "pack":
		if err := pack(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "pack:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", os.Args[1])
		os.Exit(2)
	}
}

// readArchive parses the container in one pass and returns the header plus the
// raw data region.
func readArchive(path string) (*header, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if len(raw) < 16 {
		return nil, nil, fmt.Errorf("too short")
	}
	jsonLen := int(le32(raw[4:8]))
	headerSize := int(le32(raw[12:16]))
	if 16+headerSize > len(raw) {
		return nil, nil, fmt.Errorf("header size %d exceeds file", headerSize)
	}
	body := raw[16 : 16+jsonLen]
	// The stored json is padded; trim to the final closing brace.
	end := len(body)
	for end > 0 && body[end-1] != '}' {
		end--
	}
	var h header
	if err := json.Unmarshal(body[:end], &h); err != nil {
		return nil, nil, fmt.Errorf("header json: %w", err)
	}
	return &h, raw[16+headerSize:], nil
}

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func put32(b []byte, v uint32) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
}

// unpack writes every file to disk, preserving the directory structure.
func unpack(archive, dir string) error {
	h, data, err := readArchive(archive)
	if err != nil {
		return err
	}
	return walk(h.Files, "", func(rel string, e *fileEntry) error {
		if e.Files != nil || e.Unpacked || e.Link != "" {
			return nil
		}
		off, err := strconv.ParseInt(e.Offset, 10, 64)
		if err != nil {
			return nil
		}
		if off < 0 || off+int64(e.Size) > int64(len(data)) {
			return fmt.Errorf("%s: offset %d size %d out of range", rel, off, e.Size)
		}
		out := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data[off:off+int64(e.Size)], 0o644)
	})
}

// walk visits every leaf entry with its slash-separated relative path.
func walk(files map[string]*fileEntry, prefix string, fn func(string, *fileEntry) error) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		e := files[n]
		rel := n
		if prefix != "" {
			rel = prefix + "/" + n
		}
		if e.Files != nil {
			if err := walk(e.Files, rel, fn); err != nil {
				return err
			}
			continue
		}
		if err := fn(rel, e); err != nil {
			return err
		}
	}
	return nil
}

// pack rebuilds an archive from a directory: every file is laid out
// consecutively, offsets updated, and integrity recomputed.
func pack(dir, archive string) error {
	h := &header{Files: map[string]*fileEntry{}}
	var order []string
	var paths []string

	root := filepath.Clean(dir)
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		paths = append(paths, rel)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		entry := &fileEntry{Size: int64(len(b))}
		entry.Integrity = computeIntegrity(b)
		insert(h.Files, rel, entry)
		return nil
	})
	if err != nil {
		return err
	}

	// Layout: data written in path order, offsets assigned as we go.
	var data []byte
	sort.Strings(paths)
	for _, rel := range paths {
		e := lookup(h.Files, rel)
		if e == nil {
			continue
		}
		e.Offset = strconv.FormatInt(int64(len(data)), 10)
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		data = append(data, b...)
		order = append(order, rel)
	}
	_ = order

	hb, err := json.Marshal(h)
	if err != nil {
		return err
	}
	// Pad the json so the header length stays 4-byte aligned, matching what
	// Chromium's reader expects.
	for len(hb)%4 != 0 {
		hb = append(hb, ' ')
	}
	headerSize := 8 + len(hb) // two length words plus the json

	out := make([]byte, 16+headerSize+len(data))
	put32(out[0:4], 4)
	put32(out[4:8], uint32(len(hb)))
	put32(out[8:12], uint32(len(hb)))
	put32(out[12:16], uint32(headerSize))
	copy(out[16:16+len(hb)], hb)
	copy(out[16+headerSize:], data)

	if err := os.WriteFile(archive, out, 0o644); err != nil {
		return err
	}
	fmt.Printf("packed %d files, %d bytes\n", len(paths), len(out))
	return nil
}

// insert puts entry at a slash-separated path, creating directories.
func insert(root map[string]*fileEntry, rel string, e *fileEntry) {
	parts := splitPath(rel)
	cur := root
	for i, p := range parts {
		if i == len(parts)-1 {
			cur[p] = e
			return
		}
		n, ok := cur[p]
		if !ok || n.Files == nil {
			n = &fileEntry{Files: map[string]*fileEntry{}}
			cur[p] = n
		}
		cur = n.Files
	}
}

func lookup(root map[string]*fileEntry, rel string) *fileEntry {
	parts := splitPath(rel)
	cur := root
	for i, p := range parts {
		n, ok := cur[p]
		if !ok {
			return nil
		}
		if i == len(parts)-1 {
			return n
		}
		cur = n.Files
	}
	return nil
}

func splitPath(rel string) []string {
	var out []string
	cur := ""
	for _, r := range rel {
		if r == '/' {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// computeIntegrity builds the Chromium integrity record for one payload.
func computeIntegrity(b []byte) *integrity {
	const blockSize = 4 << 20
	sum := sha256.Sum256(b)
	rec := &integrity{
		Algorithm: "SHA256",
		Hash:      hex.EncodeToString(sum[:]),
		BlockSize: blockSize,
	}
	if len(b) == 0 {
		rec.Blocks = []string{rec.Hash}
		return rec
	}
	for off := 0; off < len(b); off += blockSize {
		end := off + blockSize
		if end > len(b) {
			end = len(b)
		}
		s := sha256.Sum256(b[off:end])
		rec.Blocks = append(rec.Blocks, hex.EncodeToString(s[:]))
	}
	return rec
}
