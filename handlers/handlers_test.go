package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"url-shortener/cache"
	"url-shortener/storage"
)

// These are HTTP-level integration tests: a real Storage (Postgres) and,
// where noted, a real Cache (Redis) sit behind the handlers, exercised
// through h.Routes()'s ServeMux via httptest — no network sockets, no
// mocking. Skipped (not failed) when the required TEST_* env vars aren't
// set, since there's real infrastructure behind these tests.

var aliasCounter atomic.Int64

// uniqueAlias returns a base62-safe alias that's unique for this test
// process run, so tests never collide with leftover rows from a previous
// run against a database that isn't truncated between runs.
func uniqueAlias(prefix string) string {
	return fmt.Sprintf("%s%d%d", prefix, time.Now().UnixNano(), aliasCounter.Add(1))
}

func setupTestHandler(t *testing.T) *Handler {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping handlers integration tests")
	}

	store, err := storage.New(dbURL, "../storage/schema.sql")
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	return New(store, nil, "http://localhost:8080")
}

func setupTestHandlerWithCache(t *testing.T) *Handler {
	t.Helper()

	h := setupTestHandler(t)

	redisURL := os.Getenv("TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("TEST_REDIS_URL not set; skipping cache-dependent handlers tests")
	}
	c, err := cache.New(redisURL)
	if err != nil {
		t.Fatalf("connect to test redis: %v", err)
	}
	t.Cleanup(func() { c.Close() })

	h.cache = c
	return h
}

func postForm(t *testing.T, mux http.Handler, path string, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func get(t *testing.T, mux http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// shortCodeFromBody extracts the code from a "Short URL: <base>/<code>"
// response body.
func shortCodeFromBody(t *testing.T, body string) string {
	t.Helper()
	body = strings.TrimSpace(body)
	idx := strings.LastIndex(body, "/")
	if idx == -1 {
		t.Fatalf("could not find code in response body: %q", body)
	}
	return body[idx+1:]
}

func TestShorten_Success(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Short URL:") {
		t.Errorf("body = %q, want it to contain %q", rec.Body.String(), "Short URL:")
	}
}

func TestShorten_InvalidURL(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"not-a-url"}})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d, body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestShorten_MissingURL(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := postForm(t, mux, "/shorten", url.Values{})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestShortenAndRedirect_CustomAlias(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()
	alias := uniqueAlias("alias")

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})
	if rec.Code != http.StatusOK {
		t.Fatalf("shorten status = %d, body: %s", rec.Code, rec.Body.String())
	}

	rec = get(t, mux, "/"+alias)
	if rec.Code != http.StatusFound {
		t.Fatalf("redirect status = %d, want %d", rec.Code, http.StatusFound)
	}
	if loc := rec.Header().Get("Location"); loc != "https://example.com" {
		t.Errorf("Location = %q, want %q", loc, "https://example.com")
	}
}

func TestShorten_DuplicateAlias(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()
	alias := uniqueAlias("dup")

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})
	if rec.Code != http.StatusOK {
		t.Fatalf("first shorten status = %d, body: %s", rec.Code, rec.Body.String())
	}

	rec = postForm(t, mux, "/shorten", url.Values{"url": {"https://other.com"}, "alias": {alias}})
	if rec.Code != http.StatusConflict {
		t.Errorf("second shorten (duplicate alias) status = %d, want %d, body: %s", rec.Code, http.StatusConflict, rec.Body.String())
	}
}

func TestShorten_ReservedAlias(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {"urls"}})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d, body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestRedirect_NotFound(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := get(t, mux, "/"+uniqueAlias("missing"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestRedirect_Expired(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()
	alias := uniqueAlias("expiring")

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}, "expiry": {"1s"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("shorten status = %d, body: %s", rec.Code, rec.Body.String())
	}

	time.Sleep(1200 * time.Millisecond)

	rec = get(t, mux, "/"+alias)
	if rec.Code != http.StatusGone {
		t.Errorf("status after expiry = %d, want %d", rec.Code, http.StatusGone)
	}
}

func TestShorten_InvalidExpiry(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "expiry": {"not-a-duration"}})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestGetOne(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()
	alias := uniqueAlias("getone")

	postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})

	rec := get(t, mux, "/urls/"+alias)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != "https://example.com" {
		t.Errorf("body = %q, want %q", body, "https://example.com")
	}
}

func TestDelete(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()
	alias := uniqueAlias("todelete")

	postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})

	req := httptest.NewRequest(http.MethodDelete, "/urls/"+alias, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	rec = get(t, mux, "/"+alias)
	if rec.Code != http.StatusNotFound {
		t.Errorf("redirect after delete status = %d, want %d", rec.Code, http.StatusNotFound)
	}

	req = httptest.NewRequest(http.MethodDelete, "/urls/"+alias, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("second delete status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestHealth(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()

	rec := get(t, mux, "/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != "ok" {
		t.Errorf("body = %q, want %q", body, "ok")
	}
}

func TestListAll(t *testing.T) {
	h := setupTestHandler(t)
	mux := h.Routes()
	alias := uniqueAlias("listed")

	postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})

	rec := get(t, mux, "/urls")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), alias) {
		t.Errorf("body does not contain expected alias %q: %s", alias, rec.Body.String())
	}
}

// --- Cache-dependent tests: require both TEST_DATABASE_URL and TEST_REDIS_URL ---

func TestRedirect_CacheMissThenHit(t *testing.T) {
	h := setupTestHandlerWithCache(t)
	mux := h.Routes()
	alias := uniqueAlias("cached")

	postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})

	rec := get(t, mux, "/"+alias)
	if rec.Code != http.StatusFound {
		t.Fatalf("1st redirect status = %d, want %d", rec.Code, http.StatusFound)
	}
	if got := rec.Header().Get("X-Cache"); got != "MISS" {
		t.Errorf("1st redirect X-Cache = %q, want %q", got, "MISS")
	}

	rec = get(t, mux, "/"+alias)
	if rec.Code != http.StatusFound {
		t.Fatalf("2nd redirect status = %d, want %d", rec.Code, http.StatusFound)
	}
	if got := rec.Header().Get("X-Cache"); got != "HIT" {
		t.Errorf("2nd redirect X-Cache = %q, want %q", got, "HIT")
	}
}

func TestDelete_InvalidatesCache(t *testing.T) {
	h := setupTestHandlerWithCache(t)
	mux := h.Routes()
	alias := uniqueAlias("delcache")

	postForm(t, mux, "/shorten", url.Values{"url": {"https://example.com"}, "alias": {alias}})

	// Populate the cache.
	rec := get(t, mux, "/"+alias)
	if got := rec.Header().Get("X-Cache"); got != "MISS" {
		t.Fatalf("setup: expected MISS populating cache, got %q", got)
	}
	rec = get(t, mux, "/"+alias)
	if got := rec.Header().Get("X-Cache"); got != "HIT" {
		t.Fatalf("setup: expected cache to be populated (HIT), got %q", got)
	}

	req := httptest.NewRequest(http.MethodDelete, "/urls/"+alias, nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want %d", rec.Code, http.StatusOK)
	}

	// A cache bug would serve a stale 302 here instead of a 404.
	rec = get(t, mux, "/"+alias)
	if rec.Code != http.StatusNotFound {
		t.Errorf("redirect after delete status = %d, want %d (stale cache not invalidated)", rec.Code, http.StatusNotFound)
	}
}
