package manager

// media_cache.go keeps originals for every picture the runtime has seen.
//
// The client downloads a received picture on its own schedule, so the path a
// message record carries is empty exactly when a consumer needs it. Once the
// file exists it is copied here, keyed by md5, so later events never depend on
// the client's cache again: the id is stable, deduplicated by content, and it
// survives the client clearing its own directory.

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	mediaCacheMaxAge  = 7 * 24 * time.Hour
	mediaCacheMaxSize = int64(10 << 30)
)

// mediaCache is a content-addressed store under <data>/media.
type mediaCache struct {
	root  string
	idx   string
	mu    sync.Mutex
	index map[string]string
	dirty bool
}

func newMediaCache(dataDir string) *mediaCache {
	// Absolute on purpose: the consumer is another process with its own working
	// directory, so a relative path would resolve to nothing on its side.
	root := absPath(filepath.Join(dataDir, "media"))
	c := &mediaCache{
		root:  root,
		idx:   absPath(filepath.Join(dataDir, "media-index.json")),
		index: make(map[string]string),
	}
	if raw, err := os.ReadFile(c.idx); err == nil {
		_ = json.Unmarshal(raw, &c.index)
	}
	c.cleanup(time.Now())
	return c
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

const mediaKeyPrefix = "bfmedia:"

func stableKey(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	sum := sha1.Sum([]byte(strings.ToLower(id)))
	return hex.EncodeToString(sum[:8])
}

func KeyFor(md5, path string) string {
	if k := strings.ToLower(strings.TrimSpace(md5)); k != "" {
		return k
	}
	if path == "" {
		return ""
	}
	sum := sha1.Sum([]byte(strings.ToLower(path)))
	return hex.EncodeToString(sum[:8])
}

func (c *mediaCache) Path(key string) string {
	if p, ok := c.Lookup(key); ok {
		return p
	}
	return ""
}

func (c *mediaCache) Lookup(md5 string) (string, bool) {
	md5 = strings.ToLower(strings.TrimSpace(md5))
	if md5 == "" {
		return "", false
	}
	c.mu.Lock()
	p, ok := c.index[md5]
	c.mu.Unlock()
	if !ok {
		return "", false
	}
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	return p, true
}

func (c *mediaCache) Adopt(md5, src, name string) string {
	md5 = strings.ToLower(strings.TrimSpace(md5))
	if md5 == "" || src == "" {
		return src
	}
	if p, ok := c.Lookup(md5); ok {
		return p
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(src))
	}
	if ext == "" {
		ext = ".bin"
	}
	day := "misc"
	if fi, err := os.Stat(src); err == nil {
		day = fi.ModTime().Format("20060102")
	}
	dir := filepath.Join(c.root, day)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return src
	}
	dst := filepath.Join(dir, md5+ext)
	if err := copyFile(src, dst); err != nil {
		return src
	}

	c.mu.Lock()
	c.index[md5] = dst
	c.dirty = true
	c.mu.Unlock()
	c.flush()
	c.cleanup(time.Now())
	return dst
}

func (c *mediaCache) ReservePath(key, name string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" || c == nil {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		ext = ".bin"
	}
	dir := filepath.Join(c.root, "download")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return filepath.Join(dir, key+ext)
}

func (c *mediaCache) Register(key, path string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" || path == "" {
		return path
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	c.mu.Lock()
	c.index[key] = path
	c.dirty = true
	c.mu.Unlock()
	c.flush()
	c.cleanup(time.Now())
	return path
}

// cleanup removes expired media first, then oldest files until the 10 GiB cap is met.
// Only files referenced by this cache index are removed, never QQ's own directories.
func (c *mediaCache) cleanup(now time.Time) {
	c.cleanupWithLimits(now, mediaCacheMaxAge, mediaCacheMaxSize)
}

func (c *mediaCache) cleanupWithLimits(now time.Time, maxAge time.Duration, maxSize int64) {
	if c == nil {
		return
	}
	type item struct {
		key, path string
		size      int64
		mod       time.Time
	}
	c.mu.Lock()
	root, _ := filepath.Abs(c.root)
	itemsByPath := make(map[string]item)
	for key, path := range c.index {
		abs, absErr := filepath.Abs(path)
		inside := absErr == nil && strings.HasPrefix(abs, root+string(os.PathSeparator))
		fi, err := os.Stat(path)
		if !inside || err != nil || !fi.Mode().IsRegular() {
			delete(c.index, key)
			c.dirty = true
			continue
		}
		itemsByPath[abs] = item{key: key, path: abs, size: fi.Size(), mod: fi.ModTime()}
	}
	c.mu.Unlock()

	_ = filepath.WalkDir(c.root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || strings.HasSuffix(entry.Name(), ".part") {
			return nil
		}
		fi, err := entry.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil
		}
		if _, ok := itemsByPath[abs]; !ok {
			itemsByPath[abs] = item{path: abs, size: fi.Size(), mod: fi.ModTime()}
		}
		return nil
	})
	items := make([]item, 0, len(itemsByPath))
	for _, it := range itemsByPath {
		items = append(items, it)
	}

	remove := make(map[string]bool)
	var total int64
	for _, it := range items {
		if now.Sub(it.mod) > maxAge {
			remove[it.path] = true
			continue
		}
		total += it.size
	}
	fresh := make([]item, 0, len(items))
	for _, it := range items {
		if !remove[it.path] {
			fresh = append(fresh, it)
		}
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].mod.Before(fresh[j].mod) })
	for _, it := range fresh {
		if total <= maxSize {
			break
		}
		remove[it.path] = true
		total -= it.size
	}
	if len(remove) == 0 {
		c.flush()
		return
	}
	c.mu.Lock()
	for path := range remove {
		abs, err := filepath.Abs(path)
		if err != nil || !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
			continue
		}
		_ = os.Remove(abs)
		for key, indexedPath := range c.index {
			indexedAbs, _ := filepath.Abs(indexedPath)
			if indexedAbs == abs {
				delete(c.index, key)
				c.dirty = true
			}
		}
	}
	c.mu.Unlock()
	c.flush()
}

func (c *mediaCache) flush() {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return
	}
	c.dirty = false
	snapshot := make(map[string]string, len(c.index))
	for k, v := range c.index {
		snapshot[k] = v
	}
	c.mu.Unlock()

	raw, err := json.MarshalIndent(snapshot, "", " ")
	if err != nil {
		return
	}
	tmp := c.idx + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, c.idx)
}

func copyFile(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".part"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
