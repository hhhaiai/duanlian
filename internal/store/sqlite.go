package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"shortlink/internal/link"

	_ "modernc.org/sqlite"
)

const maximumCodeAttempts = 10

var ErrNotFound = errors.New("link not found")

type Link struct {
	Code      string
	TargetURL string
	CreatedAt time.Time
}

type SQLite struct {
	db *sql.DB
}

func Open(path string) (*SQLite, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0o750); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	dsnURL := &url.URL{Scheme: "file", Path: absolutePath}
	query := dsnURL.Query()
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "synchronous(FULL)")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(ON)")
	dsnURL.RawQuery = query.Encode()

	db, err := sql.Open("sqlite", dsnURL.String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)

	store := &SQLite{db: db}
	if err := store.initialize(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

func (s *SQLite) initialize(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	const schema = `
CREATE TABLE IF NOT EXISTS links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    target_url TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL
);`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	return nil
}

func (s *SQLite) CreateOrGet(ctx context.Context, target string, random io.Reader) (Link, bool, error) {
	existing, err := s.getByTarget(ctx, target)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Link{}, false, err
	}

	for range maximumCodeAttempts {
		code, err := link.GenerateCode(random)
		if err != nil {
			return Link{}, false, fmt.Errorf("generate short code: %w", err)
		}
		createdAt := time.Now().UTC()
		result, err := s.db.ExecContext(ctx,
			`INSERT OR IGNORE INTO links (code, target_url, created_at) VALUES (?, ?, ?)`,
			code, target, createdAt.Format(time.RFC3339Nano),
		)
		if err != nil {
			return Link{}, false, fmt.Errorf("insert link: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return Link{}, false, fmt.Errorf("inspect insert result: %w", err)
		}
		if rows == 1 {
			return Link{Code: code, TargetURL: target, CreatedAt: createdAt}, true, nil
		}

		existing, err = s.getByTarget(ctx, target)
		if err == nil {
			return existing, false, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Link{}, false, err
		}
	}

	return Link{}, false, fmt.Errorf("generate unique short code after %d attempts", maximumCodeAttempts)
}

func (s *SQLite) GetByCode(ctx context.Context, code string) (Link, error) {
	return scanLink(s.db.QueryRowContext(ctx,
		`SELECT code, target_url, created_at FROM links WHERE code = ?`, code,
	))
}

func (s *SQLite) getByTarget(ctx context.Context, target string) (Link, error) {
	return scanLink(s.db.QueryRowContext(ctx,
		`SELECT code, target_url, created_at FROM links WHERE target_url = ?`, target,
	))
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLink(row rowScanner) (Link, error) {
	var result Link
	var createdAt string
	if err := row.Scan(&result.Code, &result.TargetURL, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Link{}, ErrNotFound
		}
		return Link{}, fmt.Errorf("query link: %w", err)
	}
	parsed, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return Link{}, fmt.Errorf("parse link creation time: %w", err)
	}
	result.CreatedAt = parsed
	return result, nil
}

func (s *SQLite) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

func (s *SQLite) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}
	return nil
}
