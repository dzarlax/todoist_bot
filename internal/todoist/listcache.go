package todoist

import (
	"context"
	"sync"
	"time"
)

// listCacheTTL is short, because projects and labels also change in the
// Todoist apps, and the caller must not work with a list that is long outdated.
const listCacheTTL = time.Minute

// listCache keeps the complete projects and labels lists by API path.
type listCache struct {
	mu      sync.Mutex
	entries map[string]cachedList
	changes map[string]int // how many times a path was invalidated
}

type cachedList struct {
	data []byte
	at   time.Time
}

func (l *listCache) get(path string) ([]byte, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[path]
	return e.data, ok && time.Since(e.at) < listCacheTTL
}

func (l *listCache) version(path string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.changes[path]
}

// put stores a list, unless it was invalidated after version was read: then
// the data may be older than the change.
func (l *listCache) put(path string, version int, data []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changes[path] != version {
		return
	}
	if l.entries == nil {
		l.entries = map[string]cachedList{}
	}
	l.entries[path] = cachedList{data: data, at: time.Now()}
}

func (l *listCache) invalidate(path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changes == nil {
		l.changes = map[string]int{}
	}
	l.changes[path]++
	delete(l.entries, path)
}

// cachedAll is getAll that may answer with a copy up to listCacheTTL old.
func (c *Client) cachedAll(ctx context.Context, path string) ([]byte, error) {
	if data, ok := c.lists.get(path); ok {
		return data, nil
	}
	return c.freshAll(ctx, path)
}

func (c *Client) freshAll(ctx context.Context, path string) ([]byte, error) {
	version := c.lists.version(path)
	data, err := c.getAll(ctx, path, nil)
	if err == nil {
		c.lists.put(path, version, data)
	}
	return data, err
}
