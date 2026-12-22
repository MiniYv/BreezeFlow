package manager

// media_http.go exposes cached media over loopback.
//
// A file segment has no inline body: a OneBot consumer resolves it by fetching
// a URL. Pictures and videos work with a plain local path, but the file kind is
// only reachable through http, so the cache needs a reader on the network. The
// listener stays on 127.0.0.1 and only ever serves keys present in the index.

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MediaPort is where cached media is served. Internal loopback port, picked
// from a free range at startup like the bridge ports.
var MediaPort = freeLoopbackPort()

func freeLoopbackPort() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// MediaURL builds the address a consumer fetches for one cache key.
func MediaURL(key string) string {
	if key == "" {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/media/%s", MediaPort, key)
}

// newMediaURLResolver turns a file reference into a served address. A path is
// archived first so the address stays valid even after the client rotates its
// cache; an already-cached key answers immediately.
func newMediaURLResolver(cache *mediaCache) func(string) (string, bool) {
	return func(ref string) (string, bool) {
		if ref == "" {
			return "", false
		}
		if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
			return ref, true
		}
		// An injected file may carry an inline base64 payload. Materialise it in
		// the cache so get_file_url can hand the consumer a stable http address.
		if strings.HasPrefix(ref, "base64://") || strings.HasPrefix(ref, "data:") {
			payload := strings.TrimPrefix(ref, "base64://")
			if i := strings.Index(payload, ","); strings.HasPrefix(ref, "data:") && i >= 0 {
				payload = payload[i+1:]
			}
			if raw, err := base64.StdEncoding.DecodeString(payload); err == nil {
				key := stableKey(fmt.Sprintf("%x", raw))
				if cache.Path(key) == "" {
					tmp := filepath.Join(os.TempDir(), "bf-inject-"+key)
					if os.WriteFile(tmp, raw, 0o600) == nil {
						cache.Adopt(key, tmp, "inject.bin")
						os.Remove(tmp)
					}
				}
				if cache.Path(key) != "" {
					return MediaURL(key), true
				}
			}
			return "", false
		}
		// A degraded file segment carries a cache key awaiting archiving. The
		// background watch may still be downloading the original, so poll for a
		// bounded window instead of answering "not available" prematurely.
		if strings.HasPrefix(ref, mediaKeyPrefix) {
			key := strings.TrimPrefix(ref, mediaKeyPrefix)
			deadline := time.Now().Add(mediaWaitBase)
			for time.Now().Before(deadline) {
				if p := cache.Path(key); p != "" {
					return MediaURL(key), true
				}
				time.Sleep(mediaPoll)
			}
			return "", false
		}
		if p := cache.Path(ref); p != "" {
			return MediaURL(ref), true
		}
		key := KeyFor("", ref)
		if key == "" {
			return "", false
		}
		if p := cache.Path(key); p != "" {
			return MediaURL(key), true
		}
		if fileMissing(ref) {
			return "", false
		}
		cache.Adopt(key, ref, filepath.Base(ref))
		return MediaURL(key), true
	}
}

// startMediaServer serves the cache; index lookups keep arbitrary paths out.
func startMediaServer(cache *mediaCache) (*http.Server, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/media/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/media/")
		key = strings.TrimSuffix(key, "/")
		p := cache.Path(key)
		if p == "" {
			// The event may be delivered before QQ finishes its download. Wait
			// for the background watch to archive the payload instead of 404;
			// this blocks only this reader, never the event stream.
			deadline := time.Now().Add(mediaWaitBase)
			for time.Now().Before(deadline) {
				time.Sleep(mediaPoll)
				if p = cache.Path(key); p != "" {
					break
				}
			}
			if p == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		f, err := os.Open(p)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
	})
	// No write deadline: a slow consumer pulling a large file is legitimate and
	// must not be cut off mid-transfer.
	srv := &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", MediaPort),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() { _ = srv.ListenAndServe() }()
	return srv, nil
}
