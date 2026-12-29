package controlplaneinstall

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// HasCoreUser reports whether an existing PocketBase data directory already
// contains at least one PocketCargo user. A missing database or users table is
// treated as "no user yet" so an interrupted setup-user run can be retried.
func HasCoreUser(ctx context.Context, dataDir string) (bool, error) {
	dbPath := filepath.Join(dataDir, "data.db")
	info, err := os.Lstat(dbPath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, errors.New("existing PocketCargo data.db is not a regular file")
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		hasUser, err := inspectCoreUserCopy(ctx, dataDir)
		if err == nil {
			return hasUser, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if attempt < 2 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return false, lastErr
}

func inspectCoreUserCopy(ctx context.Context, dataDir string) (bool, error) {
	tempDir, err := os.MkdirTemp("", "pocketcargo-inspect-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tempDir)
	if err := os.Chmod(tempDir, 0700); err != nil {
		return false, err
	}
	// Copy the database and any WAL/SHM sidecars into a private directory so
	// SQLite never creates root-owned sidecar files in the live data directory.
	for _, name := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		source := filepath.Join(dataDir, name)
		info, statErr := os.Lstat(source)
		if os.IsNotExist(statErr) {
			continue
		}
		if statErr != nil {
			return false, statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false, fmt.Errorf("existing PocketCargo %s is not a regular file", name)
		}
		if err := copyRegularFile(source, filepath.Join(tempDir, name), 0600); err != nil {
			return false, err
		}
	}
	dbPath := filepath.Join(tempDir, "data.db")
	dsn := (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false, err
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return false, nil
		}
		return false, err
	}
	return count > 0, nil
}
