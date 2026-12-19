package manager

// media_http.go exposes cached media over loopback.
//
// A file segment has no inline body: a OneBot consumer resolves it by fetching
// a URL. Pictures and videos work with a plain local path, but the file kind is
// only reachable through http, so the cache needs a reader on the network. The
// listener stays on 127.0.0.1 and only ever serves keys present in the index.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"obrt/internal/netsec"
)

// MediaPort is where cached media is served.
const MediaPort = 30013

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
			if int64(base64.StdEncoding.DecodedLen(len(payload))) > netsec.DefaultMaxBase64Bytes+4 {
				return "", false
			}
			if raw, err := base64.StdEncoding.DecodeString(payload); err == nil {
				key := stableKey(fmt.Sprintf("%x", raw))
				if cache.Path(key) == "" {
					if tmp, err := os.CreateTemp("", "bf-inject-*"); err == nil {
						tmpPath := tmp.Name()
						_ = tmp.Chmod(0o600)
						_, werr := tmp.Write(raw)
						cerr := tmp.Close()
						if werr == nil && cerr == nil {
							cache.Adopt(key, tmpPath, "inject.bin")
						}
						_ = os.Remove(tmpPath)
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
		// Resolve symlinks, block UNC/ADS/sensitive paths, and enforce size/regular-file checks.
		safePath, err := netsec.ResolveSafeLocalFile(ref, netsec.LocalFilePolicy{
			AllowLocalFileAccess: true,
			MaxBytes:             netsec.DefaultMaxRemoteBytes,
		})
		if err != nil {
			return "", false
		}
		key := KeyFor("", safePath)
		if key == "" {
			return "", false
		}
		if p := cache.Path(key); p != "" {
			return MediaURL(key), true
		}
		cache.Adopt(key, safePath, filepath.Base(safePath))
		return MediaURL(key), true
	}
}

func isValidMediaKey(key string) bool {
	if key == "" || key == "." || key == ".." {
		return false
	}
	if strings.ContainsAny(key, "/\\\x00") || strings.Contains(key, "..") {
		return false
	}
	return true
}

func newMediaHandler(cache *mediaCache, waitBudget, pollInterval time.Duration) http.Handler {
	if waitBudget <= 0 {
		waitBudget = mediaWaitBase
	}
	if pollInterval <= 0 {
		pollInterval = mediaPoll
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/media/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/media/")
		key = strings.TrimSuffix(key, "/")
		if !isValidMediaKey(key) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		p := cache.Path(key)
		if p == "" {
			// The event may be delivered before QQ finishes its download. Wait
			// for the background watch to archive the payload instead of 404,
			// aborting immediately if the client cancels the request.
			timer := time.NewTimer(waitBudget)
			defer timer.Stop()
			ticker := time.NewTicker(pollInterval)
			defer ticker.Stop()
			for p == "" {
				select {
				case <-r.Context().Done():
					return
				case <-timer.C:
					if p = cache.Path(key); p == "" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
				case <-ticker.C:
					p = cache.Path(key)
				}
			}
		}
		f, err := os.Open(p)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if fi.Size() > netsec.DefaultMaxRemoteBytes {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		var headBuf [64]byte
		n, rerr := io.ReadFull(f, headBuf[:])
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		netsec.ApplySafeMediaHeaders(w.Header(), headBuf[:n], fi.Name())
		http.ServeContent(w, r, netsec.SanitizeFilename(fi.Name()), fi.ModTime(), f)
	})
	return mux
}

// startMediaServer serves the cache; index lookups keep arbitrary paths out.
func startMediaServer(cache *mediaCache) (*http.Server, error) {
	srv, _, err := startMediaServerOn(cache, fmt.Sprintf("127.0.0.1:%d", MediaPort))
	return srv, err
}

func startMediaServerOn(cache *mediaCache, addr string) (*http.Server, net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("media server listen %s: %w", addr, err)
	}
	srv := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           newMediaHandler(cache, mediaWaitBase, mediaPoll),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Printf("media server stopped on %s: %v", ln.Addr(), serveErr)
		}
	}()
	return srv, ln, nil
}