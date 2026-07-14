package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func openTestDatabase(t *testing.T) (*SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "links.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return db, path
}

func TestSQLiteCreateGetAndDuplicate(t *testing.T) {
	db, _ := openTestDatabase(t)
	ctx := context.Background()
	target := "https://example.com/a"

	first, created, err := db.CreateOrGet(ctx, target, bytes.NewReader(make([]byte, 7)))
	if err != nil || !created {
		t.Fatalf("CreateOrGet() = %+v, %v, %v", first, created, err)
	}
	if first.Code != "0000000" || first.TargetURL != target || first.CreatedAt.IsZero() {
		t.Fatalf("first link = %+v", first)
	}

	again, created, err := db.CreateOrGet(ctx, target, failingReader{})
	if err != nil || created {
		t.Fatalf("duplicate CreateOrGet() = %+v, %v, %v", again, created, err)
	}
	if again != first {
		t.Fatalf("duplicate link = %+v, want %+v", again, first)
	}

	got, err := db.GetByCode(ctx, first.Code)
	if err != nil {
		t.Fatalf("GetByCode() error = %v", err)
	}
	if got != first {
		t.Fatalf("GetByCode() = %+v, want %+v", got, first)
	}
}

func TestSQLiteSeparatesSameTargetByDomainAndPromotion(t *testing.T) {
	db, _ := openTestDatabase(t)
	ctx := context.Background()
	target := "https://example.com/register"

	first, created, err := db.CreateOrGetRoute(ctx, target, "https://a.example.com", "campaign-a", bytes.NewReader(make([]byte, 7)))
	if err != nil || !created {
		t.Fatalf("first CreateOrGetRoute() = %+v, %v, %v", first, created, err)
	}
	second, created, err := db.CreateOrGetRoute(ctx, target, "https://b.example.com", "campaign-b", bytes.NewReader(bytes.Repeat([]byte{1}, 7)))
	if err != nil || !created {
		t.Fatalf("second CreateOrGetRoute() = %+v, %v, %v", second, created, err)
	}
	if first.Code == second.Code || first.BaseURL == second.BaseURL || first.PromotionCode == second.PromotionCode {
		t.Fatalf("routes were not separated: first=%+v second=%+v", first, second)
	}

	again, created, err := db.CreateOrGetRoute(ctx, target, "https://a.example.com", "campaign-a", failingReader{})
	if err != nil || created || again != first {
		t.Fatalf("duplicate CreateOrGetRoute() = %+v, %v, %v", again, created, err)
	}
}

func TestSQLiteMigratesLegacyLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`
CREATE TABLE links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    target_url TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL
);
INSERT INTO links (code, target_url, created_at)
VALUES ('legacy1', 'https://example.com/legacy', '2026-07-14T00:00:00Z');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open() migration error = %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.BindLegacyBaseURL(ctx, "https://old.example.com"); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetByCode(ctx, "legacy1")
	if err != nil {
		t.Fatal(err)
	}
	if got.TargetURL != "https://example.com/legacy" || got.BaseURL != "https://old.example.com" || got.PromotionCode != "" {
		t.Fatalf("migrated link = %+v", got)
	}
	if err := db.BindLegacyBaseURL(ctx, "https://new.example.com"); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetByCode(ctx, "legacy1")
	if err != nil || got.BaseURL != "https://old.example.com" {
		t.Fatalf("legacy binding drifted: %+v, %v", got, err)
	}
}

func TestSQLiteRepairsPartialMultiDomainSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.db")
	partial, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = partial.Exec(`
CREATE TABLE links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    target_url TEXT NOT NULL,
    public_base_url TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
INSERT INTO links (code, target_url, public_base_url, created_at)
VALUES ('partial1', 'https://example.com/partial', 'https://old.example.com', '2026-07-14T00:00:00Z');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := partial.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open() repair error = %v", err)
	}
	defer db.Close()
	got, err := db.GetByCode(context.Background(), "partial1")
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != "https://old.example.com" || got.PromotionCode != "" {
		t.Fatalf("repaired link = %+v", got)
	}
}

func TestSQLiteRetriesShortCodeCollision(t *testing.T) {
	db, _ := openTestDatabase(t)
	ctx := context.Background()

	if _, _, err := db.CreateOrGet(ctx, "https://example.com/first", bytes.NewReader(make([]byte, 7))); err != nil {
		t.Fatalf("first CreateOrGet() error = %v", err)
	}
	random := append(make([]byte, 7), bytes.Repeat([]byte{1}, 7)...)
	second, created, err := db.CreateOrGet(ctx, "https://example.com/second", bytes.NewReader(random))
	if err != nil || !created {
		t.Fatalf("second CreateOrGet() = %+v, %v, %v", second, created, err)
	}
	if second.Code != "1111111" {
		t.Fatalf("second code = %q", second.Code)
	}
}

func TestSQLiteReturnsNotFound(t *testing.T) {
	db, _ := openTestDatabase(t)
	_, err := db.GetByCode(context.Background(), "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByCode() error = %v", err)
	}
}

func TestSQLitePersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "links.db")
	ctx := context.Background()
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	created, _, err := db.CreateOrGet(ctx, "https://example.com/persisted", rand.Reader)
	if err != nil {
		t.Fatalf("CreateOrGet() error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	defer reopened.Close()
	got, err := reopened.GetByCode(ctx, created.Code)
	if err != nil || got != created {
		t.Fatalf("GetByCode() = %+v, %v", got, err)
	}
}

func TestSQLitePing(t *testing.T) {
	db, _ := openTestDatabase(t)
	if err := db.Ping(context.Background()); err != nil {
		t.Fatalf("Ping() error = %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("random source should not be read")
}
