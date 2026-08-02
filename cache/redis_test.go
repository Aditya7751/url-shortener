package cache

import (
	"context"
	"os"
	"testing"
	"time"
)

// setupTestCache connects to a real Redis via TEST_REDIS_URL and flushes its
// keyspace so each test starts clean. Skipped (not failed) when
// TEST_REDIS_URL isn't set — these are integration tests against a real
// Redis, not unit tests.
func setupTestCache(t *testing.T) *Cache {
	t.Helper()

	redisURL := os.Getenv("TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("TEST_REDIS_URL not set; skipping cache integration tests")
	}

	c, err := New(redisURL)
	if err != nil {
		t.Fatalf("connect to test redis: %v", err)
	}

	if err := c.client.FlushDB(context.Background()).Err(); err != nil {
		t.Fatalf("flush test redis db: %v", err)
	}

	t.Cleanup(func() { c.Close() })
	return c
}

func TestCacheGet_Miss(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	url, hit := c.Get(ctx, "doesnotexist")
	if hit {
		t.Errorf("Get(unknown code) hit = true, want false")
	}
	if url != "" {
		t.Errorf("Get(unknown code) url = %q, want empty", url)
	}
}

func TestCacheSetGet_Hit(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	c.Set(ctx, "mycode", "https://example.com", nil)

	url, hit := c.Get(ctx, "mycode")
	if !hit {
		t.Fatalf("Get(%q) hit = false, want true", "mycode")
	}
	if url != "https://example.com" {
		t.Errorf("Get(%q) url = %q, want %q", "mycode", url, "https://example.com")
	}
}

func TestCacheSet_NoExpiryMeansNoTTL(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	c.Set(ctx, "permanent", "https://example.com", nil)

	ttl, err := c.client.TTL(ctx, key("permanent")).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl != -1 {
		t.Errorf("TTL for a no-expiry key = %v, want -1 (no expiration)", ttl)
	}
}

func TestCacheSet_TTLMatchesExpiry(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	expiresAt := time.Now().UTC().Add(10 * time.Second)
	c.Set(ctx, "expiring", "https://example.com", &expiresAt)

	ttl, err := c.client.TTL(ctx, key("expiring")).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl <= 0 || ttl > 10*time.Second {
		t.Errorf("TTL = %v, want in (0s, 10s]", ttl)
	}
}

func TestCacheSet_AlreadyExpiredNotCached(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	past := time.Now().UTC().Add(-1 * time.Hour)
	c.Set(ctx, "already-expired", "https://example.com", &past)

	_, hit := c.Get(ctx, "already-expired")
	if hit {
		t.Errorf("Get(already-expired code) hit = true, want false (Set should have skipped caching it)")
	}
}

func TestCacheDelete(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	c.Set(ctx, "todelete", "https://example.com", nil)
	if _, hit := c.Get(ctx, "todelete"); !hit {
		t.Fatal("setup: expected cache hit before delete")
	}

	c.Delete(ctx, "todelete")

	if _, hit := c.Get(ctx, "todelete"); hit {
		t.Errorf("Get after Delete: hit = true, want false")
	}
}

func TestCacheDelete_NonexistentKeyIsNoop(t *testing.T) {
	c := setupTestCache(t)
	ctx := context.Background()

	// Should not panic or error visibly for a key that was never set.
	c.Delete(ctx, "never-existed")
}
