package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"url-shortener/cache"
	"url-shortener/handlers"
	"url-shortener/storage"
)

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	var (
		port       = getenv("PORT", "8080")
		schemaPath = getenv("SCHEMA_PATH", "storage/schema.sql")
		baseURL    = getenv("BASE_URL", "http://localhost:"+port)
	)

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required, e.g. postgres://postgres:<password>@localhost:5432/urlshortener?sslmode=disable")
	}

	store, err := storage.New(databaseURL, schemaPath)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	// Redis is optional: unset REDIS_URL runs the app Postgres-only. If it
	// IS set, fail fast on a bad value or an unreachable Redis, the same
	// fail-fast philosophy as DATABASE_URL.
	var redisCache *cache.Cache
	if redisURL := os.Getenv("REDIS_URL"); redisURL != "" {
		redisCache, err = cache.New(redisURL)
		if err != nil {
			log.Fatalf("connect to redis: %v", err)
		}
		defer redisCache.Close()
		log.Println("Redis cache enabled")
	} else {
		log.Println("REDIS_URL not set; running without caching")
	}

	h := handlers.New(store, redisCache, baseURL)

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      h.Routes(),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Trigger graceful shutdown on SIGINT/SIGTERM (Docker sends SIGTERM).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("Listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Server error: %v", err)
		}
	}()

	<-ctx.Done()
	stop()
	log.Println("Shutting down...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("Shutdown error: %v", err)
	}
	log.Println("Server stopped cleanly")
}
