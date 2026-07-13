package store

import (
	"bytes"
	"context"
	"crypto/rand"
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
