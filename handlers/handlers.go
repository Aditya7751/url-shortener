package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"url-shortener/cache"
	"url-shortener/storage"
	"url-shortener/utils"
)

type Handler struct {
	store   *storage.Storage
	cache   *cache.Cache // nil if REDIS_URL wasn't configured; caching is optional
	baseURL string
}

func New(store *storage.Storage, redisCache *cache.Cache, baseURL string) *Handler {
	return &Handler{store: store, cache: redisCache, baseURL: strings.TrimRight(baseURL, "/")}
}

// Routes registers every endpoint on a method-aware ServeMux (Go 1.22+),
// so routing is consistent and each handler no longer inspects r.Method.
func (h *Handler) Routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /shorten", h.Shorten)
	mux.HandleFunc("GET /urls", h.ListAll)
	mux.HandleFunc("GET /urls/{code}", h.GetOne)
	mux.HandleFunc("DELETE /urls/{code}", h.Delete)
	mux.HandleFunc("GET /health", h.Health)
	mux.HandleFunc("GET /{code}", h.Redirect)
	mux.HandleFunc("GET /{$}", h.Root)
	return mux
}

func (h *Handler) Shorten(w http.ResponseWriter, r *http.Request) {
	url := strings.TrimSpace(r.FormValue("url"))
	if url == "" {
		http.Error(w, "URL is required", http.StatusBadRequest)
		return
	}
	if err := utils.ValidateURL(url); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	alias := strings.TrimSpace(r.FormValue("alias"))
	if alias != "" {
		if err := utils.ValidateAlias(alias); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	expiresAt, err := parseExpiry(r.FormValue("expiry"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	code, err := h.store.Save(r.Context(), url, alias, expiresAt)
	if err != nil {
		if errors.Is(err, storage.ErrAliasTaken) {
			http.Error(w, fmt.Sprintf("alias %q is already taken", alias), http.StatusConflict)
			return
		}
		http.Error(w, "Error saving URL", http.StatusInternalServerError)
		return
	}

	fmt.Fprintf(w, "Short URL: %s/%s\n", h.baseURL, code)
}

// parseExpiry turns the optional "expiry" form value (a Go duration string
// such as "24h" or "1s") into an absolute UTC expiry time. An empty string
// means the link never expires (nil).
func parseExpiry(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return nil, fmt.Errorf("expiry must be a positive duration such as 24h, 30m, or 90s")
	}
	t := time.Now().UTC().Add(d)
	return &t, nil
}

func (h *Handler) Redirect(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")

	if h.cache != nil {
		if url, hit := h.cache.Get(r.Context(), code); hit {
			w.Header().Set("X-Cache", "HIT")
			h.countClickAndRedirect(w, r, code, url)
			return
		}
	}

	originalURL, expiresAt, err := h.store.Get(r.Context(), code)
	if err != nil {
		if errors.Is(err, storage.ErrExpired) {
			http.Error(w, "This URL has expired", http.StatusGone)
			return
		}
		http.NotFound(w, r)
		return
	}

	if h.cache != nil {
		w.Header().Set("X-Cache", "MISS")
		h.cache.Set(r.Context(), code, originalURL, expiresAt)
	}
	h.countClickAndRedirect(w, r, code, originalURL)
}

// countClickAndRedirect increments the click count (best-effort — a failure
// there shouldn't block the redirect) and sends the client on their way.
func (h *Handler) countClickAndRedirect(w http.ResponseWriter, r *http.Request, code, url string) {
	if err := h.store.IncrementClicks(r.Context(), code); err != nil {
		log.Printf("increment clicks for %q: %v", code, err)
	}
	http.Redirect(w, r, url, http.StatusFound)
}

func (h *Handler) ListAll(w http.ResponseWriter, r *http.Request) {
	infos, err := h.store.GetAll(r.Context())
	if err != nil {
		http.Error(w, "Error While Loading URLS", http.StatusInternalServerError)
		return
	}
	for _, info := range infos {
		expiry := "never"
		if info.ExpiresAt != nil {
			expiry = info.ExpiresAt.UTC().Format(time.RFC3339)
			if time.Now().UTC().After(*info.ExpiresAt) {
				expiry += " (expired)"
			}
		}
		fmt.Fprintf(w, "\n\nShortened URL:%s/%s\n   Original URL:%s\n   Expires:%s\n", h.baseURL, info.Code, info.OriginalURL, expiry)
	}
}

func (h *Handler) GetOne(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	url, _, err := h.store.Get(r.Context(), code)
	if err != nil {
		if errors.Is(err, storage.ErrExpired) {
			http.Error(w, "URL has expired", http.StatusGone)
			return
		}
		http.Error(w, "URL Not Found", http.StatusNotFound)
		return
	}
	fmt.Fprint(w, url)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if err := h.store.Delete(r.Context(), code); err != nil {
		http.Error(w, "URL Not Found", http.StatusNotFound)
		return
	}
	if h.cache != nil {
		h.cache.Delete(r.Context(), code)
	}
	fmt.Fprint(w, "Deleted")
}

func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	fmt.Fprint(w, "ok")
}

func (h *Handler) Root(w http.ResponseWriter, r *http.Request) {
	fmt.Fprint(w, "URL shortener. POST /shorten with a 'url' field to create a short link.\n")
}

func (h *Handler) Close() error {
	return h.store.Close()
}
