package manager

// media_resolve.go picks the path a consumer should read for one element.
//
// The client downloads a received original on its own schedule, so the path a
// record carries is often empty at the moment an event goes out. The answer is
// a three step fallback: our own cache by content key, the client's copy when
// it already exists, and a wait scaled to the payload while the client finishes
// its download. A hiccup here used to be permanent -- the element was emitted
// once and never revisited -- so a timeout also arms a background watch that
// adopts the file whenever it does arrive.

import (
	"context"
	"time"

	"obrt/internal/host/qq"
)

const (
	// mediaWaitBase is the delay for a small payload already on the CDN.
	mediaWaitBase = 30 * time.Second
	// mediaWaitLarge covers a multi-megabyte original, which the client pulls
	// in seconds rather than milliseconds.
	mediaWaitLarge = 45 * time.Second
	// mediaPoll is the re-check interval inside that window.
	mediaPoll = 150 * time.Millisecond
	// mediaWatchLife bounds the background wait after the event already went
	// out degraded. The archive is only useful if it lands while the message is
	// still recent, and an unbounded watch would leak a goroutine per picture.
	mediaWatchLife = 180 * time.Second
)

// mediaFacts pulls the identifying fields out of one element. Pictures are the
// only kind with a content hash on this client.
func mediaFacts(el ntElement) (md5, name, path string, size int64, isPic bool) {
	switch {
	case el.Pic != nil:
		return el.Pic.MD5, el.Pic.FileName, el.Pic.SourcePath, parseNumericID(el.Pic.FileSize), true
	case el.Video != nil:
		return stableKey(firstNonEmpty(el.ElementID, el.Video.FilePath)), el.Video.FileName, el.Video.FilePath, parseNumericID(el.Video.FileSize), false
	case el.Ptt != nil:
		return el.Ptt.MD5, "", el.Ptt.FilePath, 0, false
	case el.File != nil:
		return stableKey(firstNonEmpty(el.File.FileUUID, el.ElementID, el.File.FilePath)), el.File.FileName, el.File.FilePath, parseNumericID(el.File.FileSize), false
	}
	return "", "", "", 0, false
}

// reserveTarget asks the cache for a path QQ can download into directly. A
// file element whose record path is empty has no other way to become readable.
func reserveTarget(cache *mediaCache, el ntElement, key, name string) string {
	if cache == nil || key == "" {
		return ""
	}
	if el.File == nil && el.Video == nil && el.Pic == nil && el.Ptt == nil {
		return ""
	}
	return cache.ReservePath(key, name)
}

// mediaWaitFor scales the wait with the payload: a thumbnail is ready almost at
// once, a two megabyte original is not.
func mediaWaitFor(size int64) time.Duration {
	if size >= 1<<20 {
		return mediaWaitLarge
	}
	return mediaWaitBase
}

// mediaSource returns a readable path for one element, or empty. For a file
// element the cached address is published through urlRef: that kind has no
// inline body, so a consumer can only fetch it over http.
func (l *qqLink) mediaSource(svc *qq.Service, m ntMsg, el ntElement, urlRef *string) string {
	md5, name, path, size, isPic := mediaFacts(el)
	key := KeyFor(md5, path)
	// A locally built element (this account's own send) has a real file but
	// no content hash, so KeyFor yields nothing and the consumer would get a
	// bare path with no url. Derive the key from the path in that case.
	if key == "" && path != "" {
		key = KeyFor("", path)
	}
	if path == "" && key == "" {
		return ""
	}
	if l.cache != nil && key != "" {
		if p, ok := l.cache.Lookup(key); ok {
			publishURL(el, key, urlRef)
			return p
		}
	}
	// Already readable: archive and return at once.
	if path != "" && !fileMissing(path) {
		return l.adoptElement(el, key, path, name, urlRef)
	}
	// Not readable yet: kick off the client download and archive in the
	// background. Never block the single event loop: one slow picture used to
	// stall every later message for tens of seconds. A file/video resolves by
	// its stable key through get_file_url; image/voice get the served URL.
	if svc != nil && (isPic || el.File != nil || el.Ptt != nil || el.Video != nil) && key != "" {
		target := reserveTarget(l.cache, el, key, name)
		requestDownload(svc, m, el, target)
		go l.watchEither(target, path, key, name, mediaWatchLife)
		publishURL(el, key, urlRef)
		l.warnMedia("pending", el, key, path, size, "")
		return ""
	}
	l.warnMedia("no-source", el, key, path, size, "")
	return ""
}

// adoptElement archives one readable element and returns the consumer path.
func (l *qqLink) adoptElement(el ntElement, key, path, name string, urlRef *string) string {
	if l.cache == nil || key == "" {
		return path
	}
	// Voice goes out as wav: the client payload is a Silk variant that common
	// decoders reject, and a consumer has no other way to read it.
	if el.Ptt != nil {
		if wav := l.cache.voiceWav(key, path, el.Ptt.Duration); wav != "" {
			return wav
		}
	}
	// Archive before answering: the consumer then reads a path that stays valid
	// after the client rotates its own cache, and never a half-written file
	// because Adopt publishes atomically.
	publishURL(el, key, urlRef)
	return l.cache.Adopt(key, path, name)
}

// publishURL fills the http address for a file element only: pictures, videos
// and voice notes already resolve from their local path.
func publishURL(el ntElement, key string, urlRef *string) {
	if urlRef == nil || key == "" {
		return
	}
	// Every media segment can be delivered through the cache's http address:
	// a consumer resolves it only when it needs the bytes, so the event itself
	// never waits for the client's download.
	*urlRef = MediaURL(key)
}

// watchOriginal waits for a payload the client is still downloading and adopts
// it once it lands, so a picture that missed its event is still cached.
func (l *qqLink) watchOriginal(src, key, name string, life time.Duration) {
	deadline := time.Now().Add(life)
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		if l.cache == nil {
			return
		}
		if _, ok := l.cache.Lookup(key); ok {
			return
		}
		if fileMissing(src) {
			continue
		}
		l.cache.Adopt(key, src, name)
		return
	}
}

// watchEither watches two candidate paths and archives the first that lands.
// QQ may write a media payload either into our reserved target or into the path
// carried by the record; waiting on both avoids a stale file_id.
func (l *qqLink) watchEither(a, b, key, name string, life time.Duration) {
	deadline := time.Now().Add(life)
	for time.Now().Before(deadline) {
		time.Sleep(mediaPoll)
		if l.cache == nil {
			return
		}
		if _, ok := l.cache.Lookup(key); ok {
			return
		}
		for _, src := range []string{a, b} {
			if src != "" && !fileMissing(src) {
				l.cache.Adopt(key, src, name)
				return
			}
		}
	}
}

// archive copies into the cache off the event loop: a large original must not
// stall the messages behind it.
func (l *qqLink) archive(key, src, name string) {
	c := l.cache
	if c == nil || key == "" || src == "" {
		return
	}
	go c.Adopt(key, src, name)
}

// requestDownload asks the client to fetch one original. The reply only says
// the request was accepted; the file shows up in the path the record carries.
// Failure is expected on old records the client has already dropped.
func requestDownload(svc *qq.Service, m ntMsg, el ntElement, target string) {
	if m.MsgID == "" || el.ElementID == "" || m.PeerUID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = svc.Call("downloadMedia", m.MsgID, m.ChatType, m.PeerUID, el.ElementID, target).Do(ctx, nil)
}
