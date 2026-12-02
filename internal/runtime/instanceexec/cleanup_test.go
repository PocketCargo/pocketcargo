package instanceexec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestPruneUsesDiscoveredContainerAndChecksOwnership(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	t.Setenv("CLEANUP_LOG", log)
	script := `#!/bin/sh
case "$1" in
 ps) echo pc-abcdefghijklmno-v1; echo pc-abcdefghijklmno-v2;;
 inspect) case "$*" in *-v1*) version=old;; *) version=current;; esac; printf '{"Config":{"Labels":{"pc.instance_id":"abcdefghijklmno","pc.version_id":"%s"}},"State":{"Running":false}}\n' "$version";;
 rm) printf '%s\n' "$*" >> "$CLEANUP_LOG";;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	host := &domain.Host{AccessMode: domain.AccessModeLocal}
	if err := RemoveContainers(context.Background(), host, "abcdefghijklmno", "old", 1, false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "-v1") || strings.Contains(string(raw), "-v2") || strings.Contains(string(raw), "-g") {
		t.Fatalf("wrong cleanup target %s", raw)
	}
	if err := RemoveContainers(context.Background(), host, "another-owner", "old", 1, false); err == nil {
		t.Fatal("removed a foreign container")
	}
}
