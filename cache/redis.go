package cache

import (
	"context"
	"log"
	"time"

	"github.com/redis/go-redis/v9"
)

// Cache is a cache-aside layer in front of storage. It is an optimization,
// never a correctness dependency: every method degrades to a logged no-op
// (miss on read, silent skip on write) rather than failing the caller when
// Redis is unreachable.
type Cache struct {
	client *redis.Client
}

func New(redisURL string) (*Cache, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, err
	}

	client := redis.NewClient(opts)
	if err := client.Ping(context.Background()).Err(); err != nil {
		return nil, err
	}

	return &Cache{client: client}, nil
}

// Get returns the cached original URL for code and whether it was a hit.
func (c *Cache) Get(ctx context.Context, code string) (string, bool) {
	val, err := c.client.Get(ctx, key(code)).Result()
	if err != nil {
		if err != redis.Nil {
			log.Printf("cache get %q: %v", code, err)
		}
		return "", false
	}
	return val, true
}

// Set caches url for code. If expiresAt is non-nil, the key's TTL is set to
// match it, so Redis's own expiry doubles as a consistency check against the
// storage-layer expiry check. A cache write failure is logged and swallowed.
func (c *Cache) Set(ctx context.Context, code, url string, expiresAt *time.Time) {
	var ttl time.Duration
	if expiresAt != nil {
		ttl = time.Until(*expiresAt)
		if ttl <= 0 {
			return
		}
	}
	if err := c.client.Set(ctx, key(code), url, ttl).Err(); err != nil {
		log.Printf("cache set %q: %v", code, err)
	}
}

// Delete invalidates the cached entry for code, if any.
func (c *Cache) Delete(ctx context.Context, code string) {
	if err := c.client.Del(ctx, key(code)).Err(); err != nil {
		log.Printf("cache delete %q: %v", code, err)
	}
}

func (c *Cache) Close() error {
	return c.client.Close()
}

func key(code string) string {
	return "url:" + code
}
