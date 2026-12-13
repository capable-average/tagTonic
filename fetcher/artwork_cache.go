package fetcher

import (
	"bytes"
	"container/list"
	"context"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const defaultArtworkCacheBytes = 32 * 1024 * 1024 // 32 MiB

type cacheEntry struct {
	key  string
	data []byte
}

// CachedArtworkFetcher wraps an ArtworkFetcher with a bounded, concurrency-safe
// album-level LRU cache and singleflight request coalescing.
type CachedArtworkFetcher struct {
	base     ArtworkFetcher
	batchCtx context.Context
	maxBytes int

	mu       sync.Mutex
	curBytes int
	entries  map[string]*list.Element
	lru      *list.List
	group    singleflight.Group
}

// NewCachedArtworkFetcher creates a bounded album-level artwork cache scoped to batchCtx.
func NewCachedArtworkFetcher(batchCtx context.Context, base ArtworkFetcher, maxBytes int) *CachedArtworkFetcher {
	if batchCtx == nil {
		batchCtx = context.Background()
	}
	if maxBytes <= 0 {
		maxBytes = defaultArtworkCacheBytes
	}
	return &CachedArtworkFetcher{
		base:     base,
		batchCtx: batchCtx,
		maxBytes: maxBytes,
		entries:  make(map[string]*list.Element),
		lru:      list.New(),
	}
}

// albumCacheKey builds a normalized album identity key.
// Returns "" when either artist or album is empty so unrelated albums are not conflated.
func albumCacheKey(artist, album string) string {
	normAlbum := normalizeMetadata(album)
	normArtist := normalizeMetadata(artist)
	if normAlbum == "" || normArtist == "" {
		return ""
	}
	return normArtist + "\x00" + normAlbum
}

// Fetch returns cached album artwork when available, combines concurrent misses
// for the same album, and respects caller cancellation.
func (c *CachedArtworkFetcher) Fetch(ctx context.Context, title, artist, album string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := albumCacheKey(artist, album)
	if key == "" || strings.TrimSpace(album) == "" {
		return c.base.Fetch(ctx, title, artist, album)
	}

	if cached, ok := c.get(key); ok {
		return cached, nil
	}

	ch := c.group.DoChan(key, func() (any, error) {
		if cached, ok := c.get(key); ok {
			return cached, nil
		}
		fetchCtx, cancel := context.WithTimeout(c.batchCtx, 30*time.Second)
		defer cancel()

		data, err := c.base.Fetch(fetchCtx, title, artist, album)
		if err != nil {
			return nil, err
		}
		if len(data) > 0 {
			c.put(key, data)
		}
		return bytes.Clone(data), nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		data, _ := res.Val.([]byte)
		return bytes.Clone(data), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *CachedArtworkFetcher) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.lru.MoveToFront(elem)
	entry := elem.Value.(*cacheEntry)
	return bytes.Clone(entry.data), true
}

func (c *CachedArtworkFetcher) put(key string, data []byte) {
	if len(data) == 0 || len(data) > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*cacheEntry)
		c.curBytes -= len(entry.data)
		entry.data = bytes.Clone(data)
		c.curBytes += len(entry.data)
		c.lru.MoveToFront(elem)
	} else {
		entry := &cacheEntry{key: key, data: bytes.Clone(data)}
		elem := c.lru.PushFront(entry)
		c.entries[key] = elem
		c.curBytes += len(entry.data)
	}

	for c.curBytes > c.maxBytes && c.lru.Len() > 0 {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		c.lru.Remove(oldest)
		entry := oldest.Value.(*cacheEntry)
		delete(c.entries, entry.key)
		c.curBytes -= len(entry.data)
	}
}

func (c *CachedArtworkFetcher) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
}

func (c *CachedArtworkFetcher) Bytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes
}
