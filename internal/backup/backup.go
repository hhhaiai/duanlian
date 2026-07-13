package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

func Create(ctx context.Context, databasePath, outputPath string) (returnErr error) {
	source, err := filepath.Abs(databasePath)
	if err != nil {
		return fmt.Errorf("resolve database path: %w", err)
	}
	destination, err := filepath.Abs(outputPath)
	if err != nil {
		return fmt.Errorf("resolve backup path: %w", err)
	}
	if source == destination {
		return fmt.Errorf("backup path must differ from database path")
	}
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("inspect source database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source database is not a regular file")
	}
	if _, err := os.Stat(destination); err == nil {
		return fmt.Errorf("backup destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect backup destination: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}

	dsnURL := &url.URL{Scheme: "file", Path: source}
	query := dsnURL.Query()
	query.Add("_pragma", "busy_timeout(5000)")
	dsnURL.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", dsnURL.String())
	if err != nil {
		return fmt.Errorf("open source database: %w", err)
	}
	defer func() {
		if err := db.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("close source database: %w", err)
		}
	}()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping source database: %w", err)
	}

	escapedDestination := strings.ReplaceAll(destination, "'", "''")
	if _, err := db.ExecContext(ctx, "VACUUM INTO '"+escapedDestination+"'"); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("create sqlite backup: %w", err)
	}
	if err := os.Chmod(destination, 0o600); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("secure backup permissions: %w", err)
	}
	return nil
}
