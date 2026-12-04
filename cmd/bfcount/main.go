// Command bfcount is the deployment counter behind the one-shot install script.
//
// It exists so that every copy of the script, wherever it has been copied to,
// reads the same number: the script never stores a total itself, it asks this
// single endpoint. The value lives in one small file.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type counter struct {
	mu   sync.Mutex
	path string
}

func (c *counter) read() int64 {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// bump increments under a lock and rewrites the file atomically, so a crash
// mid-write cannot leave a truncated number behind.
func (c *counter) bump() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.read() + 1
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatInt(n, 10)), 0o644); err != nil {
		return n
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return n
	}
	return n
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9100", "listen address")
	file := flag.String("file", "/var/lib/bf-count/count", "counter file")
	flag.Parse()

	if dir := filepath.Dir(*file); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("bfcount: create dir: %v", err)
		}
	}
	c := &counter{path: *file}

	http.HandleFunc("/count", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		var total int64
		switch r.Method {
		case http.MethodPost:
			total = c.bump()
		default:
			c.mu.Lock()
			total = c.read()
			c.mu.Unlock()
		}
		_ = json.NewEncoder(w).Encode(map[string]int64{"total": total})
	})
	http.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	})

	log.Printf("bfcount listening on %s, file %s", *addr, *file)
	if err := http.ListenAndServe(*addr, nil); err != nil {
		log.Fatalf("bfcount: %v", err)
	}
}