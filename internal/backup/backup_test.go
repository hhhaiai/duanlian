package backup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"shortlink/internal/store"
)

func TestCreateProducesReadableConsistentDatabase(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.db")
	destination := filepath.Join(directory, "snapshots", "backup.db")
	db, err := store.Open(source)
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	created, _, err := db.CreateOrGet(context.Background(), "https://example.com/persisted", bytes.NewReader(make([]byte, 7)))
	if err != nil {
		t.Fatalf("CreateOrGet() error = %v", err)
	}
	defer db.Close()

	if err := Create(context.Background(), source, destination); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	backupDB, err := store.Open(destination)
	if err != nil {
		t.Fatalf("open backup error = %v", err)
	}
	defer backupDB.Close()
	got, err := backupDB.GetByCode(context.Background(), created.Code)
	if err != nil || got != created {
		t.Fatalf("backup GetByCode() = %+v, %v", got, err)
	}
}

func TestCreateRejectsUnsafePaths(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.db")
	db, err := store.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	t.Run("same source and destination", func(t *testing.T) {
		if err := Create(context.Background(), source, source); err == nil {
			t.Fatal("Create() error = nil")
		}
	})

	t.Run("destination exists", func(t *testing.T) {
		destination := filepath.Join(directory, "existing.db")
		if err := os.WriteFile(destination, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Create(context.Background(), source, destination); err == nil {
			t.Fatal("Create() error = nil")
		}
		got, err := os.ReadFile(destination)
		if err != nil || string(got) != "keep" {
			t.Fatalf("existing destination changed: %q, %v", got, err)
		}
	})

	t.Run("source missing", func(t *testing.T) {
		if err := Create(context.Background(), filepath.Join(directory, "missing.db"), filepath.Join(directory, "out.db")); err == nil {
			t.Fatal("Create() error = nil")
		}
	})
}

func TestCreateSupportsQuoteInDestinationPath(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.db")
	db, err := store.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(directory, "owner's backup.db")
	if err := Create(context.Background(), source, destination); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := os.Stat(destination); err != nil {
		t.Fatalf("backup does not exist: %v", err)
	}
}
