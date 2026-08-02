package storage

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"url-shortener/utils"
)

// setupTestStorage connects to a real Postgres via TEST_DATABASE_URL and
// truncates the urls table so each test starts from a clean slate. Tests are
// skipped (not failed) when TEST_DATABASE_URL isn't set, since these are
// integration tests against a real database, not unit tests — see
// ARCHITECTURE.md and REQUIRED_READING.md for why mocking SQL wasn't worth it
// at this project's size.
func setupTestStorage(t *testing.T) *Storage {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping storage integration tests")
	}

	s, err := New(dbURL, "schema.sql")
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}

	if _, err := s.db.Exec("TRUNCATE TABLE urls RESTART IDENTITY"); err != nil {
		t.Fatalf("truncate urls table: %v", err)
	}

	t.Cleanup(func() { s.Close() })
	return s
}

func TestSave_RandomCode(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	code, err := s.Save(ctx, "https://example.com", "", nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if len(code) != utils.DefaultCodeLength {
		t.Errorf("code length = %d, want %d", len(code), utils.DefaultCodeLength)
	}

	url, expiresAt, err := s.Get(ctx, code)
	if err != nil {
		t.Fatalf("Get(%q): %v", code, err)
	}
	if url != "https://example.com" {
		t.Errorf("Get(%q) url = %q, want %q", code, url, "https://example.com")
	}
	if expiresAt != nil {
		t.Errorf("Get(%q) expiresAt = %v, want nil", code, expiresAt)
	}
}

func TestSave_CustomAlias(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	code, err := s.Save(ctx, "https://example.com", "mylink", nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if code != "mylink" {
		t.Errorf("code = %q, want %q", code, "mylink")
	}

	url, _, err := s.Get(ctx, "mylink")
	if err != nil {
		t.Fatalf("Get(%q): %v", "mylink", err)
	}
	if url != "https://example.com" {
		t.Errorf("Get(%q) url = %q, want %q", "mylink", url, "https://example.com")
	}
}

func TestSave_AliasTaken(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	if _, err := s.Save(ctx, "https://example.com", "taken", nil); err != nil {
		t.Fatalf("first Save: %v", err)
	}

	_, err := s.Save(ctx, "https://other.com", "taken", nil)
	if !errors.Is(err, ErrAliasTaken) {
		t.Errorf("second Save with same alias: err = %v, want ErrAliasTaken", err)
	}
}

func TestGet_NotFound(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	_, _, err := s.Get(ctx, "doesnotexist")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(unknown code): err = %v, want ErrNotFound", err)
	}
}

func TestGet_Expired(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	past := time.Now().UTC().Add(-1 * time.Hour)
	code, err := s.Save(ctx, "https://example.com", "", &past)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	_, _, err = s.Get(ctx, code)
	if !errors.Is(err, ErrExpired) {
		t.Errorf("Get(expired code): err = %v, want ErrExpired", err)
	}
}

func TestGet_FutureExpiryReturned(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	future := time.Now().UTC().Add(1 * time.Hour)
	code, err := s.Save(ctx, "https://example.com", "", &future)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	url, expiresAt, err := s.Get(ctx, code)
	if err != nil {
		t.Fatalf("Get(%q): %v", code, err)
	}
	if url != "https://example.com" {
		t.Errorf("url = %q, want %q", url, "https://example.com")
	}
	if expiresAt == nil {
		t.Fatal("expiresAt = nil, want a non-nil time close to the saved expiry")
	}
	if diff := expiresAt.Sub(future).Abs(); diff > time.Second {
		t.Errorf("expiresAt = %v, want close to %v (diff %v)", expiresAt, future, diff)
	}
}

func TestDelete(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	code, err := s.Save(ctx, "https://example.com", "", nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := s.Delete(ctx, code); err != nil {
		t.Fatalf("Delete(%q): %v", code, err)
	}

	if _, _, err := s.Get(ctx, code); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete: err = %v, want ErrNotFound", err)
	}

	if err := s.Delete(ctx, code); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete: err = %v, want ErrNotFound", err)
	}
}

func TestIncrementClicks(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	code, err := s.Save(ctx, "https://example.com", "", nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	for i := 0; i < 3; i++ {
		if err := s.IncrementClicks(ctx, code); err != nil {
			t.Fatalf("IncrementClicks #%d: %v", i, err)
		}
	}

	infos, err := s.GetAll(ctx)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	found := false
	for _, info := range infos {
		if info.Code == code {
			found = true
			if info.ClickCount != 3 {
				t.Errorf("ClickCount = %d, want 3", info.ClickCount)
			}
		}
	}
	if !found {
		t.Fatalf("code %q not found in GetAll results", code)
	}
}

func TestGetAll(t *testing.T) {
	s := setupTestStorage(t)
	ctx := context.Background()

	wantCodes := map[string]string{
		"alias-one": "https://one.example.com",
		"alias-two": "https://two.example.com",
	}
	for alias, url := range wantCodes {
		if _, err := s.Save(ctx, url, alias, nil); err != nil {
			t.Fatalf("Save(%q): %v", alias, err)
		}
	}

	infos, err := s.GetAll(ctx)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	if len(infos) != len(wantCodes) {
		t.Fatalf("GetAll returned %d entries, want %d", len(infos), len(wantCodes))
	}
	for _, info := range infos {
		wantURL, ok := wantCodes[info.Code]
		if !ok {
			t.Errorf("unexpected code %q in GetAll results", info.Code)
			continue
		}
		if info.OriginalURL != wantURL {
			t.Errorf("GetAll[%q].OriginalURL = %q, want %q", info.Code, info.OriginalURL, wantURL)
		}
	}
}
