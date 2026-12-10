package app

import (
	"github.com/ficaa1/micko/internal/core"
	"github.com/ficaa1/micko/internal/ui/logs"
)

// detailCacheCap bounds cached workflow details per connection scope.
const detailCacheCap = 32

// Node log cache limits: cap both entry count and retained bytes so large logs
// cannot grow memory without bound.
const (
	logCacheCap           = 32
	logCacheMaxEntryLines = logs.MaxLines
	logCacheMaxEntryBytes = 2 << 20  // 2 MiB per pod log
	logCacheMaxTotalBytes = 16 << 20 // 16 MiB across all cached pod logs
)

type detailCacheEntry struct {
	ref core.Ref
	wf  core.Workflow
}

// detailCache is a bounded MRU cache of recently fetched workflow details,
// keyed by Ref (namespace, name, UID) and cleared on scope switches.
type detailCache struct {
	entries []detailCacheEntry
}

func (c *detailCache) get(ref core.Ref) (core.Workflow, bool) {
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].ref == ref {
			e := c.entries[i]
			if i != len(c.entries)-1 {
				copy(c.entries[i:], c.entries[i+1:])
				c.entries[len(c.entries)-1] = e
			}
			return e.wf, true
		}
	}
	return core.Workflow{}, false
}

func (c *detailCache) put(wf core.Workflow) {
	ref := wf.Summary.Ref
	if ref.UID == "" {
		return
	}
	for i := range c.entries {
		if c.entries[i].ref == ref {
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = detailCacheEntry{ref: ref, wf: wf}
			return
		}
	}
	if len(c.entries) >= detailCacheCap {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = detailCacheEntry{ref: ref, wf: wf}
		return
	}
	c.entries = append(c.entries, detailCacheEntry{ref: ref, wf: wf})
}

func (c *detailCache) deleteUID(uid string) {
	if uid == "" {
		return
	}
	for i := range c.entries {
		if c.entries[i].ref.UID == uid {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			return
		}
	}
}

func (c *detailCache) clear() {
	c.entries = nil
}

type logCacheKey struct {
	ref        core.Ref
	podName    string
	container  string
	timestamps bool
}

type logCacheEntry struct {
	key     logCacheKey
	records []core.LogRecord
	bytes   int
}

// logCache is a bounded MRU cache of completed pod-scoped log streams, keyed
// by workflow ref, pod, container and timestamps setting.
type logCache struct {
	entries    []logCacheEntry
	totalBytes int
}

func (c *logCache) get(key logCacheKey) ([]core.LogRecord, bool) {
	if key.ref.UID == "" || key.podName == "" {
		return nil, false
	}
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].key == key {
			e := c.entries[i]
			if i != len(c.entries)-1 {
				copy(c.entries[i:], c.entries[i+1:])
				c.entries[len(c.entries)-1] = e
			}
			return e.records, true
		}
	}
	return nil, false
}

func (c *logCache) put(key logCacheKey, records []core.LogRecord, bytes int) {
	if key.ref.UID == "" || key.podName == "" || len(records) == 0 {
		return
	}
	if len(records) > logCacheMaxEntryLines || bytes > logCacheMaxEntryBytes {
		return
	}
	c.delete(key)
	copied := append([]core.LogRecord(nil), records...)
	c.entries = append(c.entries, logCacheEntry{key: key, records: copied, bytes: bytes})
	c.totalBytes += bytes
	for len(c.entries) > logCacheCap || (len(c.entries) > 1 && c.totalBytes > logCacheMaxTotalBytes) {
		c.totalBytes -= c.entries[0].bytes
		c.entries = c.entries[1:]
	}
}

func (c *logCache) delete(key logCacheKey) {
	for i := range c.entries {
		if c.entries[i].key == key {
			c.totalBytes -= c.entries[i].bytes
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			return
		}
	}
}

func (c *logCache) deleteUID(uid string) {
	if uid == "" {
		return
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.key.ref.UID == uid {
			c.totalBytes -= e.bytes
			continue
		}
		kept = append(kept, e)
	}
	c.entries = kept
}

func (c *logCache) deletePod(uid, podName string) {
	if uid == "" || podName == "" {
		return
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.key.ref.UID == uid && e.key.podName == podName {
			c.totalBytes -= e.bytes
			continue
		}
		kept = append(kept, e)
	}
	c.entries = kept
}

func (c *logCache) clear() {
	c.entries = nil
	c.totalBytes = 0
}
