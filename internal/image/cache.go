package image

import (
	"container/list"
	"crypto/sha256"
	"sync"
)

// Preparing an image decodes, scales and re-encodes it. An agent that looks at
// the same screenshot again, or a resumed turn that re-reads it, should not pay
// for that twice.
const (
	cacheEntries = 32
	cacheBytes   = 64 << 20
)

type fitCache struct {
	mu    sync.Mutex
	order *list.List // front = most recent; values are *fitEntry
	byKey map[[32]byte]*list.Element
	size  int
}

type fitEntry struct {
	key [32]byte
	f   Fitted
}

var prepared = newFitCache()

func newFitCache() *fitCache {
	return &fitCache{order: list.New(), byKey: map[[32]byte]*list.Element{}}
}

func (c *fitCache) get(key [32]byte) (Fitted, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.byKey[key]
	if !ok {
		return Fitted{}, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*fitEntry).f, true
}

func (c *fitCache) put(key [32]byte, f Fitted) {
	cost := len(f.Ref.URL)
	if cost > cacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[key]; ok {
		c.size -= len(el.Value.(*fitEntry).f.Ref.URL)
		c.order.Remove(el)
	}
	c.byKey[key] = c.order.PushFront(&fitEntry{key: key, f: f})
	c.size += cost
	for c.order.Len() > cacheEntries || c.size > cacheBytes {
		el := c.order.Back()
		e := el.Value.(*fitEntry)
		c.order.Remove(el)
		delete(c.byKey, e.key)
		c.size -= len(e.f.Ref.URL)
	}
}

func digest(data []byte) [32]byte { return sha256.Sum256(data) }
