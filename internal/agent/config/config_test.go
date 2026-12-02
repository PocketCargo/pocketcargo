package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadInstanceConfigs_BackupModeValidation(t *testing.T) {
	dir := t.TempDir()
	writeInstanceConfig(t, dir, "a.json", `{
  "instance_id": "ins-a",
  "backup_mode": "invalid",
  "db_path": "/tmp/ins-a/pb_data/data.db",
  "litestream": { "enabled": false }
}`)

	_, err := LoadInstanceConfigs(dir)
	if err == nil || !strings.Contains(err.Error(), "backup_mode must be daily_full or streaming") {
		t.Fatalf("expected backup_mode validation error, got: %v", err)
	}
}

func TestLoadInstanceConfigs_StreamingRequiresLitestream(t *testing.T) {
	dir := t.TempDir()
	writeInstanceConfig(t, dir, "a.json", `{
  "instance_id": "ins-a",
  "backup_mode": "streaming",
  "db_path": "/tmp/ins-a/pb_data/data.db",
  "litestream": { "enabled": false }
}`)

	_, err := LoadInstanceConfigs(dir)
	if err == nil || !strings.Contains(err.Error(), "litestream.enabled must be true when backup_mode=streaming") {
		t.Fatalf("expected streaming+litestream validation error, got: %v", err)
	}
}

func TestLoadInstanceConfigs_StreamingAcceptedWhenLitestreamEnabled(t *testing.T) {
	dir := t.TempDir()
	writeInstanceConfig(t, dir, "a.json", `{
  "instance_id": "ins-a",
  "backup_mode": "streaming",
  "db_path": "/tmp/ins-a/pb_data/data.db",
  "litestream": { "enabled": true }
}`)
	writeInstanceConfig(t, dir, "b.json", `{
  "instance_id": "ins-b",
  "backup_mode": "daily_full",
  "db_path": "/tmp/ins-b/pb_data/data.db",
  "litestream": { "enabled": false }
}`)

	items, err := LoadInstanceConfigs(dir)
	if err != nil {
		t.Fatalf("expected valid configs, got error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 configs, got: %d", len(items))
	}
	if items[0].InstanceID != "ins-a" || items[1].InstanceID != "ins-b" {
		t.Fatalf("unexpected sorted items: %#v", items)
	}
}

func writeInstanceConfig(t *testing.T, dir string, name string, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config %s: %v", name, err)
	}
}
