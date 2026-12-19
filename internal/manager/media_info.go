package manager

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/model"
	"obrt/internal/onebot"
)

const tempFileMaxAge = time.Hour

// newMediaInfoResolver builds a strictly read-only media metadata lookup over
// mediaCache. Only files indexed inside cache.root are ever returned, so an
// arbitrary filesystem path cannot be probed through get_image/get_record/get_file.
func newMediaInfoResolver(cache *mediaCache) onebot.MediaInfoFunc {
	return func(_ context.Context, ref string) (onebot.MediaInfo, bool, error) {
		return resolveCachedMedia(cache, ref)
	}
}

// newCacheCleaner builds a clean_cache handler that runs mediaCache retention
// cleanup and sweeps expired regular files under tempDir (defaulting to qq.TempDir).
func newCacheCleaner(cache *mediaCache, tempDir string) onebot.CacheCleanerFunc {
	return func(_ context.Context) (onebot.CleanCacheResult, error) {
		dir := tempDir
		if dir == "" {
			dir = qq.TempDir
		}
		return cleanMediaAndTemp(cache, dir, time.Now(), mediaCacheMaxAge, mediaCacheMaxSize, tempFileMaxAge)
	}
}

// Credentials implements onebot's optional credential capability directly on qqLink
// by reusing the existing bridge.js RPCs (qzoneCookies, qzonePSkey, qzoneClientKey, qzoneSKey).
func (l *qqLink) Credentials(ctx context.Context, domain string) (onebot.CookieData, error) {
	l.mu.Lock()
	svc := l.svc
	uin := l.selfUIN
	if uin == 0 {
		uin = l.cfgUIN
	}
	l.mu.Unlock()
	if svc == nil {
		return onebot.CookieData{}, fmt.Errorf("%w: qq link pipe not attached", model.ErrOffline)
	}

	targetDomain := strings.TrimSpace(domain)
	cookies, _ := svc.QzoneCookies(ctx)

	var domainPSKey string
	if targetDomain != "" || cookies == nil || cookies["p_skey"] == "" {
		if ps, err := svc.QzonePSKey(ctx, targetDomain); err == nil {
			domainPSKey = ps
		}
	}

	var fallbackSKey string
	if (cookies == nil || cookies["skey"] == "") && uin > 0 {
		if ck, err := svc.QzoneClientKey(ctx); err == nil && ck != "" {
			if sk, serr := svc.QzoneSKey(ctx, ck, strconv.FormatInt(uin, 10)); serr == nil {
				fallbackSKey = sk
			}
		}
	}

	return buildDomainCookieData(uin, targetDomain, cookies, domainPSKey, fallbackSKey)
}

func isQzoneDomain(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	return d == "" || d == "qzone.qq.com" || strings.HasSuffix(d, ".qzone.qq.com")
}

// buildDomainCookieData assembles a domain-scoped CookieData snapshot without
// leaking qzone's p_skey onto unrelated domains when the target domain's p_skey
// query fails or returns empty.
func buildDomainCookieData(
	uin int64,
	targetDomain string,
	baseCookies map[string]string,
	domainPSKey string,
	fallbackSKey string,
) (onebot.CookieData, error) {
	qzoneScope := isQzoneDomain(targetDomain)
	var cookiesCopy map[string]string
	if len(baseCookies) > 0 {
		cookiesCopy = make(map[string]string, len(baseCookies))
		for k, v := range baseCookies {
			if !qzoneScope && k == "p_skey" {
				continue
			}
			cookiesCopy[k] = v
		}
	}

	skey := strings.TrimSpace(baseCookies["skey"])
	if skey == "" {
		skey = strings.TrimSpace(fallbackSKey)
	}

	var pskey string
	if qzoneScope {
		pskey = strings.TrimSpace(domainPSKey)
		if pskey == "" {
			pskey = strings.TrimSpace(baseCookies["p_skey"])
		}
	} else {
		// Never inherit qzone's p_skey for an explicit non-qzone domain.
		pskey = strings.TrimSpace(domainPSKey)
	}

	if skey == "" && pskey == "" {
		return onebot.CookieData{}, fmt.Errorf("qq credentials unavailable")
	}
	return onebot.CookieData{
		UIN:     uin,
		SKey:    skey,
		PSKey:   pskey,
		Cookies: cookiesCopy,
	}, nil
}

// MediaInfo exposes read-only media metadata from qqLink's cache.
func (l *qqLink) MediaInfo(_ context.Context, ref string) (onebot.MediaInfo, bool, error) {
	return resolveCachedMedia(l.cache, ref)
}

// CleanCache reclaims expired media cache entries and stale qq.TempDir files.
func (l *qqLink) CleanCache(_ context.Context) (onebot.CleanCacheResult, error) {
	return cleanMediaAndTemp(l.cache, qq.TempDir, time.Now(), mediaCacheMaxAge, mediaCacheMaxSize, tempFileMaxAge)
}

func resolveCachedMedia(cache *mediaCache, ref string) (onebot.MediaInfo, bool, error) {
	if cache == nil {
		return onebot.MediaInfo{}, false, nil
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsRune(ref, 0) {
		return onebot.MediaInfo{}, false, nil
	}

	key, path, ok := lookupReadOnlyMedia(cache, ref)
	if !ok || path == "" {
		return onebot.MediaInfo{}, false, nil
	}

	safePath, fi, ok := verifyCacheRegularFile(cache.root, path)
	if !ok {
		return onebot.MediaInfo{}, false, nil
	}
	return onebot.MediaInfo{
		File:     safePath,
		URL:      MediaURL(key),
		FileName: filepath.Base(safePath),
		FileSize: fi.Size(),
	}, true, nil
}

func lookupReadOnlyMedia(cache *mediaCache, ref string) (key, path string, ok bool) {
	candidate := extractMediaKeyCandidate(ref)
	if candidate != "" {
		if p, found := cache.Lookup(candidate); found {
			return strings.ToLower(candidate), p, true
		}
	}

	if derived := KeyFor("", ref); derived != "" {
		if p, found := cache.Lookup(derived); found {
			return derived, p, true
		}
	}

	// Read-only scan of existing index entries by exact path or bare filename.
	cleanRef := filepath.Clean(ref)
	isBareName := !strings.ContainsAny(ref, `/\`) && !strings.Contains(ref, "..")

	cache.mu.Lock()
	defer cache.mu.Unlock()
	for k, p := range cache.index {
		if filepath.Clean(p) == cleanRef || (isBareName && strings.EqualFold(filepath.Base(p), ref)) {
			return k, p, true
		}
	}
	return "", "", false
}

func extractMediaKeyCandidate(ref string) string {
	if strings.HasPrefix(ref, mediaKeyPrefix) {
		return strings.TrimSpace(strings.TrimPrefix(ref, mediaKeyPrefix))
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		u, err := url.Parse(ref)
		if err != nil {
			return ""
		}
		host := strings.ToLower(u.Hostname())
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			return ""
		}
		if strings.HasPrefix(u.Path, "/media/") {
			return strings.Trim(strings.TrimPrefix(u.Path, "/media/"), "/")
		}
		return ""
	}
	return ref
}

func verifyCacheRegularFile(root, target string) (string, os.FileInfo, bool) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", nil, false
	}
	realRoot := absRoot
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		realRoot = evalRoot
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", nil, false
	}
	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return "", nil, false
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", nil, false
	}
	fi, err := os.Stat(realTarget)
	if err != nil || !fi.Mode().IsRegular() {
		return "", nil, false
	}
	return realTarget, fi, true
}

func cleanMediaAndTemp(
	cache *mediaCache,
	tempDir string,
	now time.Time,
	mediaMaxAge time.Duration,
	mediaMaxSize int64,
	tempMaxAge time.Duration,
) (onebot.CleanCacheResult, error) {
	var res onebot.CleanCacheResult
	if cache != nil {
		before := snapshotRegularFiles(cache.root)
		cache.cleanupWithLimits(now, mediaMaxAge, mediaMaxSize)
		after := snapshotRegularFiles(cache.root)
		for path, size := range before {
			if _, stillThere := after[path]; !stillThere {
				res.MediaRemoved++
				res.BytesFreed += size
			}
		}
	}

	tempRemoved, tempBytes := cleanExpiredTempDir(tempDir, now, tempMaxAge)
	res.TempRemoved = tempRemoved
	res.BytesFreed += tempBytes
	return res, nil
}

func snapshotRegularFiles(root string) map[string]int64 {
	files := make(map[string]int64)
	if root == "" {
		return files
	}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		fi, infoErr := entry.Info()
		if infoErr != nil || !fi.Mode().IsRegular() {
			return nil
		}
		if abs, aerr := filepath.Abs(path); aerr == nil {
			files[abs] = fi.Size()
		}
		return nil
	})
	return files
}

func cleanExpiredTempDir(tempDir string, now time.Time, maxAge time.Duration) (removed int, bytesFreed int64) {
	tempDir = strings.TrimSpace(tempDir)
	if tempDir == "" {
		return 0, 0
	}
	absDir, err := filepath.Abs(tempDir)
	if err != nil || absDir == filepath.Dir(absDir) {
		return 0, 0
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return 0, 0
	}
	cutoff := now.Add(-maxAge)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		fi, infoErr := entry.Info()
		if infoErr != nil || !fi.Mode().IsRegular() {
			continue
		}
		if maxAge > 0 && fi.ModTime().After(cutoff) {
			continue
		}
		full := filepath.Join(absDir, entry.Name())
		if os.Remove(full) == nil {
			removed++
			bytesFreed += fi.Size()
		}
	}
	return removed, bytesFreed
}
