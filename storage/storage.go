package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
	"url-shortener/utils"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// maxCodeRetries bounds how many times Save regenerates a random code after a
// collision before giving up.
const maxCodeRetries = 5

// pgUniqueViolation is the Postgres error code for a unique_violation.
const pgUniqueViolation = "23505"

var (
	ErrNotFound   = errors.New("url not found")
	ErrExpired    = errors.New("url expired")
	ErrAliasTaken = errors.New("alias already in use")
)

type URLInfo struct {
	Code        string
	OriginalURL string
	CreatedAt   time.Time
	ExpiresAt   *time.Time
	ClickCount  int
}

type Storage struct {
	db *sql.DB
}

func New(dsn string, schemaPath string) (*Storage, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}

	schema, err := os.ReadFile(schemaPath)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(string(schema)); err != nil {
		return nil, err
	}

	return &Storage{
		db: db,
	}, nil
}

// Save stores a new URL and returns its short code.
//
//   - If alias is non-empty it is used verbatim as the code; a collision
//     returns ErrAliasTaken.
//   - If alias is empty a random base62 code is generated, retrying on the
//     (rare) collision.
//
// Pass nil for expiresAt to create a URL that never expires.
func (s *Storage) Save(ctx context.Context, url, alias string, expiresAt *time.Time) (string, error) {
	if alias != "" {
		if err := s.insert(ctx, alias, url, expiresAt); err != nil {
			if isUniqueViolation(err) {
				return "", ErrAliasTaken
			}
			return "", err
		}
		return alias, nil
	}

	for i := 0; i < maxCodeRetries; i++ {
		code, err := utils.GenerateShortCode(utils.DefaultCodeLength)
		if err != nil {
			return "", err
		}
		err = s.insert(ctx, code, url, expiresAt)
		if err == nil {
			return code, nil
		}
		if isUniqueViolation(err) {
			continue
		}
		return "", err
	}
	return "", errors.New("failed to generate a unique short code")
}

func (s *Storage) insert(ctx context.Context, code, url string, expiresAt *time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO urls (code, original_url, expires_at) VALUES ($1, $2, $3)`,
		code, url, expiresAt,
	)
	return err
}

// isUniqueViolation reports whether err is a Postgres unique_violation.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == pgUniqueViolation
	}
	return false
}

// Get returns the original URL for a code, along with its expiry (nil if the
// link never expires). It returns ErrNotFound if the code doesn't exist, and
// ErrExpired if it existed but has expired.
func (s *Storage) Get(ctx context.Context, code string) (string, *time.Time, error) {
	var url string
	var expiresAt sql.NullTime

	err := s.db.QueryRowContext(ctx,
		`SELECT original_url, expires_at FROM urls WHERE code = $1`,
		code,
	).Scan(&url, &expiresAt)

	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}

	if expiresAt.Valid {
		if time.Now().UTC().After(expiresAt.Time.UTC()) {
			return "", nil, ErrExpired
		}
		return url, &expiresAt.Time, nil
	}

	return url, nil, nil
}

func (s *Storage) GetAll(ctx context.Context) ([]URLInfo, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT code, original_url, created_at, expires_at, click_count FROM urls`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var infos []URLInfo
	for rows.Next() {
		var info URLInfo
		var expiresAt sql.NullTime

		if err := rows.Scan(&info.Code, &info.OriginalURL, &info.CreatedAt, &expiresAt, &info.ClickCount); err != nil {
			return nil, err
		}
		if expiresAt.Valid {
			t := expiresAt.Time
			info.ExpiresAt = &t
		}

		infos = append(infos, info)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return infos, nil
}

func (s *Storage) Close() error {
	return s.db.Close()
}

func (s *Storage) Delete(ctx context.Context, code string) error {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM urls WHERE code = $1`,
		code,
	)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if rowsAffected == 0 {
		return ErrNotFound
	}

	return nil
}

func (s *Storage) IncrementClicks(ctx context.Context, code string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE urls SET click_count=click_count+1 WHERE code=$1`, code)
	if err != nil {
		return fmt.Errorf("increment clicks: %w", err)
	}
	return nil
}
