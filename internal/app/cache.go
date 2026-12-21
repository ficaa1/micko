package app

import (
	"crypto/sha256"
	"maps"
	"time"

	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/ui/logs"
)

// detailCacheCap bounds cached workflow details per connection scope.
const detailCacheCap = 32

const (
	logCacheCap           = 32
	logCacheMaxTotalBytes = 32 << 20 // 32 MiB across all cached logs
)

type detailCacheEntry struct {
	ref      core.Ref
	wf       core.Workflow
	source   *core.ReadSource
	archived bool
}

// detailCache is a bounded MRU cache of recently fetched workflow details,
// keyed by Ref (namespace, name, UID) and cleared on scope switches.
type detailCache struct {
	entries []detailCacheEntry
}

func (c *detailCache) get(ref core.Ref) (core.Workflow, bool) {
	entry, ok := c.lookup(ref, false)
	return entry.wf, ok
}

func (c *detailCache) getArchived(ref core.Ref) (core.Workflow, bool) {
	entry, ok := c.lookup(ref, true)
	return entry.wf, ok
}

func (c *detailCache) lookup(ref core.Ref, archived bool) (detailCacheEntry, bool) {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].ref == ref && c.entries[i].archived == archived {
			e := c.entries[i]
			if i != len(c.entries)-1 {
				copy(c.entries[i:], c.entries[i+1:])
				c.entries[len(c.entries)-1] = e
			}
			return e, true
		}
	}
	return detailCacheEntry{}, false
}

func (c *detailCache) put(wf core.Workflow, archived bool, source *core.ReadSource) {
	ref := wf.Summary.Ref
	if ref.UID == "" {
		return
	}
	entry := detailCacheEntry{ref: ref, wf: wf, archived: archived, source: source}
	for i := range c.entries {
		if c.entries[i].ref == ref && c.entries[i].archived == archived {
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = entry
			return
		}
	}
	if len(c.entries) >= detailCacheCap {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = entry
		return
	}
	c.entries = append(c.entries, entry)
}

func (c *detailCache) deleteUID(uid string) {
	if uid == "" {
		return
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.ref.UID == uid {
			continue
		}
		kept = append(kept, e)
	}
	clear(c.entries[len(kept):])
	c.entries = kept
}

func (c *detailCache) clear() {
	clear(c.entries)
	c.entries = nil
}

type logCacheKey struct {
	ref       core.Ref
	podName   string
	container string
}

type podLogCursor struct {
	at     time.Time
	first  [sha256.Size]byte
	others map[[sha256.Size]byte]struct{}
}

type logCacheEntry struct {
	key         logCacheKey
	transcript  logs.Transcript
	received    int
	complete    bool
	newest      time.Time
	pods        map[string]podLogCursor
	cursorBytes int
	unresumable bool
}

func (e logCacheEntry) size() int { return e.transcript.Bytes() + e.cursorBytes }

func (e logCacheEntry) sinceTime() time.Time {
	if e.key.podName == "" {
		return e.newest.Add(-30 * time.Second).Truncate(time.Second)
	}
	return e.newest.Truncate(time.Second)
}

func (p podLogCursor) contains(r core.LogRecord) bool {
	if r.SourceTime.IsZero() || p.at.IsZero() {
		return false
	}
	if r.SourceTime.Equal(p.at) {
		hash := sha256.Sum256([]byte(r.Content))
		_, ok := p.others[hash]
		return ok || p.first == hash
	}
	return r.SourceTime.Before(p.at)
}

func (e *logCacheEntry) record(r core.LogRecord) {
	if !e.unresumable && !e.remember(r) {
		e.unresumable = true
		e.pods = nil
		e.cursorBytes = 0
	}
}

// Hashes keep the resume boundary independent of the retained text window.
func (e *logCacheEntry) remember(r core.LogRecord) bool {
	if r.SourceTime.IsZero() {
		return false
	}
	if r.SourceTime.After(e.newest) {
		e.newest = r.SourceTime
	}
	p, exists := e.pods[r.PodName]
	if r.SourceTime.Before(p.at) {
		return true
	}
	hash := sha256.Sum256([]byte(r.Content))
	switch {
	case !exists:
		p = podLogCursor{at: r.SourceTime, first: hash}
		e.cursorBytes += len(r.PodName) + sha256.Size
	case r.SourceTime.After(p.at):
		e.cursorBytes -= sha256.Size * len(p.others)
		p = podLogCursor{at: r.SourceTime, first: hash}
	case hash != p.first:
		if _, ok := p.others[hash]; !ok {
			if p.others == nil {
				p.others = make(map[[sha256.Size]byte]struct{})
			}
			p.others[hash] = struct{}{}
			e.cursorBytes += sha256.Size
		}
	}
	if e.pods == nil {
		e.pods = make(map[string]podLogCursor)
	}
	e.pods[r.PodName] = p
	return e.cursorBytes <= logCacheMaxTotalBytes
}

func (e logCacheEntry) clone() logCacheEntry {
	e.pods = maps.Clone(e.pods)
	for pod, cursor := range e.pods {
		cursor.others = maps.Clone(cursor.others)
		e.pods[pod] = cursor
	}
	return e
}

type logCache struct {
	entries    []logCacheEntry
	totalBytes int
	captureUID string // the one open stream eligible to populate the cache
}

func (c *logCache) get(key logCacheKey) (logCacheEntry, bool) {
	if key.ref.UID == "" {
		return logCacheEntry{}, false
	}
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].key == key {
			e := c.entries[i]
			if i != len(c.entries)-1 {
				copy(c.entries[i:], c.entries[i+1:])
				c.entries[len(c.entries)-1] = e
			}
			return e, true
		}
	}
	return logCacheEntry{}, false
}

func (c *logCache) put(entry logCacheEntry) {
	c.delete(entry.key)
	if entry.received == 0 {
		return
	}
	if entry.complete {
		entry.pods = nil
		entry.cursorBytes = 0
	} else if entry.unresumable || entry.size() > logCacheMaxTotalBytes {
		return
	}
	c.entries = append(c.entries, entry)
	c.totalBytes += entry.size()
	for len(c.entries) > logCacheCap || (len(c.entries) > 1 && c.totalBytes > logCacheMaxTotalBytes) {
		c.totalBytes -= c.entries[0].size()
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = logCacheEntry{}
		c.entries = c.entries[:len(c.entries)-1]
	}
}

func (c *logCache) delete(key logCacheKey) {
	for i := range c.entries {
		if c.entries[i].key == key {
			c.totalBytes -= c.entries[i].size()
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = logCacheEntry{}
			c.entries = c.entries[:len(c.entries)-1]
			return
		}
	}
}

func (c *logCache) evictRetry(before, after core.Summary) {
	if before.Ref.UID == after.Ref.UID && core.FinishedPhase(before.Phase) && !core.FinishedPhase(after.Phase) {
		c.deleteUID(after.Ref.UID)
	}
}

func (c *logCache) evictRetryResult(result core.ActionResult) {
	if result.Action == core.ActionRetry && (result.Outcome == core.ActionConfirmed || result.Outcome == core.ActionAccepted) {
		c.deleteUID(result.Target.UID)
	}
}

func (c *logCache) invalidateCapture(uid string) {
	if c.captureUID == uid {
		c.captureUID = ""
	}
}

func (c *logCache) deleteUID(uid string) {
	if uid == "" {
		return
	}
	c.invalidateCapture(uid)
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.key.ref.UID == uid {
			c.totalBytes -= e.size()
			continue
		}
		kept = append(kept, e)
	}
	clear(c.entries[len(kept):])
	c.entries = kept
}

func (c *logCache) deleteCompletedPod(uid, podName string) {
	if uid == "" || podName == "" {
		return
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.complete && e.key.ref.UID == uid && e.key.podName == podName {
			c.invalidateCapture(uid)
			c.totalBytes -= e.size()
			continue
		}
		kept = append(kept, e)
	}
	clear(c.entries[len(kept):])
	c.entries = kept
}

func (c *logCache) clear() {
	c.captureUID = ""
	clear(c.entries)
	c.entries = nil
	c.totalBytes = 0
}
