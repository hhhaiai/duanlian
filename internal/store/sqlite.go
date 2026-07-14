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
	Code          string
	TargetURL     string
	BaseURL       string
	PromotionCode string
	CreatedAt     time.Time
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
	const schema = `CREATE TABLE IF NOT EXISTS links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    target_url TEXT NOT NULL,
    public_base_url TEXT NOT NULL DEFAULT '',
    promotion_code TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE(public_base_url, target_url, promotion_code)
);`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	columns, err := s.tableColumns(ctx, "links")
	if err != nil {
		return err
	}
	for _, required := range []string{"code", "target_url", "created_at"} {
		if !columns[required] {
			return fmt.Errorf("links table is missing required column %s", required)
		}
	}
	if !columns["public_base_url"] || !columns["promotion_code"] {
		if err := s.migrateLinks(ctx, columns["public_base_url"], columns["promotion_code"]); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS links_identity_unique ON links(public_base_url, target_url, promotion_code)`); err != nil {
		return fmt.Errorf("initialize link identity index: %w", err)
	}
	return nil
}

func (s *SQLite) tableColumns(ctx context.Context, table string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, fmt.Errorf("inspect database schema: %w", err)
	}
	defer rows.Close()
	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, dataType string
		var notNull, primaryKey int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, fmt.Errorf("read database schema: %w", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("inspect database schema: %w", err)
	}
	return columns, nil
}

func (s *SQLite) migrateLinks(ctx context.Context, hasBaseURL, hasPromotionCode bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin link schema migration: %w", err)
	}
	defer tx.Rollback()
	baseURLExpression := `''`
	if hasBaseURL {
		baseURLExpression = "public_base_url"
	}
	promotionExpression := `''`
	if hasPromotionCode {
		promotionExpression = "promotion_code"
	}
	statements := []string{
		`ALTER TABLE links RENAME TO links_legacy`,
		`CREATE TABLE links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    target_url TEXT NOT NULL,
    public_base_url TEXT NOT NULL DEFAULT '',
    promotion_code TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE(public_base_url, target_url, promotion_code)
)`,
		fmt.Sprintf(`INSERT INTO links (code, target_url, public_base_url, promotion_code, created_at)
SELECT code, target_url, %s, %s, created_at FROM links_legacy`, baseURLExpression, promotionExpression),
		`DROP TABLE links_legacy`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("migrate link schema: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit link schema migration: %w", err)
	}
	return nil
}

func (s *SQLite) CreateOrGet(ctx context.Context, target string, random io.Reader) (Link, bool, error) {
	return s.CreateOrGetRoute(ctx, target, "", "", random)
}

func (s *SQLite) CreateOrGetRoute(ctx context.Context, target, baseURL, promotionCode string, random io.Reader) (Link, bool, error) {
	existing, err := s.getByIdentity(ctx, target, baseURL, promotionCode)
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
			`INSERT OR IGNORE INTO links (code, target_url, public_base_url, promotion_code, created_at) VALUES (?, ?, ?, ?, ?)`,
			code, target, baseURL, promotionCode, createdAt.Format(time.RFC3339Nano),
		)
		if err != nil {
			return Link{}, false, fmt.Errorf("insert link: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return Link{}, false, fmt.Errorf("inspect insert result: %w", err)
		}
		if rows == 1 {
			return Link{Code: code, TargetURL: target, BaseURL: baseURL, PromotionCode: promotionCode, CreatedAt: createdAt}, true, nil
		}

		existing, err = s.getByIdentity(ctx, target, baseURL, promotionCode)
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
		`SELECT code, target_url, public_base_url, promotion_code, created_at FROM links WHERE code = ?`, code,
	))
}

func (s *SQLite) BindLegacyBaseURL(ctx context.Context, baseURL string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE links SET public_base_url = ? WHERE public_base_url = ''`, baseURL); err != nil {
		return fmt.Errorf("bind legacy links to default base URL: %w", err)
	}
	return nil
}

func (s *SQLite) getByIdentity(ctx context.Context, target, baseURL, promotionCode string) (Link, error) {
	return scanLink(s.db.QueryRowContext(ctx,
		`SELECT code, target_url, public_base_url, promotion_code, created_at FROM links WHERE target_url = ? AND public_base_url = ? AND promotion_code = ?`,
		target, baseURL, promotionCode,
	))
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLink(row rowScanner) (Link, error) {
	var result Link
	var createdAt string
	if err := row.Scan(&result.Code, &result.TargetURL, &result.BaseURL, &result.PromotionCode, &createdAt); err != nil {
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
