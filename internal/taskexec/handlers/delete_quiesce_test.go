package handlers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestDeleteQuiescesContainerAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "stopped")
	t.Setenv("STOP_MARKER", marker)
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "")
	script := `#!/bin/sh
case "$1" in ps) echo container;; stop) test "${FAIL_STOP:-}" != yes || exit 1; touch "$STOP_MARKER";; esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	host := &domain.Host{AccessMode: domain.AccessModeLocal}
	instance := &domain.Instance{ID: "abcdefghijklmno", ContainerID: "pc-abcdefghijklmno", Status: domain.InstanceStatusRunning}
	if err := quiesceForDeletion(context.Background(), host, instance); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("application was not stopped before snapshot preparation")
	}
	t.Setenv("FAIL_STOP", "yes")
	if err := quiesceForDeletion(context.Background(), host, instance); err == nil {
		t.Fatal("failed stop must prevent final backup and deletion")
	}
}
