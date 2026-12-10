package app

import "github.com/ficaa1/micko/internal/core"

// detailCacheCap bounds cached workflow details per connection scope.
const detailCacheCap = 32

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
