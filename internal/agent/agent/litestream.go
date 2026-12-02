package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

const (
	litestreamConfigDir = "/etc/pocketcargo/backups"
)

func (a *Agent) reconcileLitestream(previous []config.InstanceConfig, current []config.InstanceConfig, runtimeCfg config.RuntimeConfig) error {
	if runtimeCfg.LitestreamMode == "process" {
		return a.reconcileStreamingProcesses(current, runtimeCfg)
	}
	prevMap := map[string]config.InstanceConfig{}
	for _, item := range previous {
		prevMap[item.InstanceID] = item
	}
	curMap := map[string]config.InstanceConfig{}
	for _, item := range current {
		curMap[item.InstanceID] = item
	}

	for instanceID, prev := range prevMap {
		if wantsStreaming(prev) && !wantsStreaming(curMap[instanceID]) {
			if err := removeLitestreamInstance(instanceID, runtimeCfg); err != nil {
				return err
			}
		}
	}

	for _, item := range current {
		if !wantsStreaming(item) {
			continue
		}
		if err := ensureLitestreamInstance(item, runtimeCfg); err != nil {
			return err
		}
	}
	return nil
}

func wantsStreaming(instance config.InstanceConfig) bool {
	return instance.BackupMode == "streaming" && instance.Litestream.Enabled && !instance.Paused
}

func ensureLitestreamInstance(instance config.InstanceConfig, runtimeCfg config.RuntimeConfig) error {
	storage := resolveEffectiveStorage(runtimeCfg, instance)
	if strings.TrimSpace(instance.DBPath) == "" {
		return fmt.Errorf("instance %s missing db_path", instance.InstanceID)
	}
	if strings.TrimSpace(storage.Bucket) == "" || strings.TrimSpace(storage.ObjectPrefix) == "" {
		return fmt.Errorf("instance %s missing storage bucket/object_prefix", instance.InstanceID)
	}

	configText, err := renderLitestreamConfig(instance, runtimeCfg, storage)
	if err != nil {
		return err
	}
	envText := renderLitestreamEnv(storage)
	stateDir := litestreamStateDir(runtimeCfg, instance)

	if err := os.MkdirAll(litestreamConfigDir, 0o755); err != nil {
		return fmt.Errorf("create litestream config dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(instance.DBPath), 0o755); err != nil {
		return fmt.Errorf("create db dir: %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("create litestream state dir: %w", err)
	}
	if err := normalizeRuntimeOwnership(instance, stateDir); err != nil {
		return err
	}

	if _, err := runSQLiteAsRuntimeUser(instance, "pragma journal_mode=WAL;"); err != nil {
		return fmt.Errorf("enable wal: %w", err)
	}
	oldConfig, _ := os.ReadFile(litestreamConfigPath(instance.InstanceID))
	oldEnv, _ := os.ReadFile(litestreamEnvPath(instance.InstanceID))
	changed := !bytes.Equal(oldConfig, []byte(configText)) || !bytes.Equal(oldEnv, []byte(envText))
	if err := os.WriteFile(litestreamConfigPath(instance.InstanceID), []byte(configText), 0o644); err != nil {
		return fmt.Errorf("write litestream config: %w", err)
	}
	if err := os.WriteFile(litestreamEnvPath(instance.InstanceID), []byte(envText), 0o600); err != nil {
		return fmt.Errorf("write litestream env: %w", err)
	}
	if _, err := runCommand("systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("daemon-reload: %w", err)
	}
	unit := litestreamUnit(instance.InstanceID)
	if err := restartOrEnableUnit(unit, changed); err != nil {
		return err
	}
	return nil
}

func runSQLiteAsRuntimeUser(instance config.InstanceConfig, sql string) ([]byte, error) {
	runtimeUser := strings.TrimSpace(instance.RuntimeUser)
	if runtimeUser == "" {
		return runCommand("sqlite3", instance.DBPath, sql)
	}
	return runCommand("sudo", "-n", "-u", runtimeUser, "sqlite3", instance.DBPath, sql)
}

func normalizeRuntimeOwnership(instance config.InstanceConfig, stateDir string) error {
	runtimeUser := strings.TrimSpace(instance.RuntimeUser)
	if runtimeUser == "" {
		return nil
	}
	dbDir := filepath.Dir(instance.DBPath)
	if _, err := runCommand("chown", "-R", runtimeUser+":"+runtimeUser, dbDir, stateDir); err != nil {
		return fmt.Errorf("chown litestream paths: %w", err)
	}
	return nil
}

func removeLitestreamInstance(instanceID string, runtimeCfg config.RuntimeConfig) error {
	_ = runtimeCfg
	unit := litestreamUnit(instanceID)
	if _, err := runCommand("systemctl", "disable", "--now", unit); err != nil {
		var exitErr *exec.ExitError
		if !strings.Contains(err.Error(), "not loaded") && !strings.Contains(err.Error(), "No such file") {
			_ = exitErr
			return fmt.Errorf("disable litestream unit %s: %w", unit, err)
		}
	}
	_ = os.Remove(litestreamConfigPath(instanceID))
	_ = os.Remove(litestreamEnvPath(instanceID))
	_ = os.RemoveAll(filepath.Join(runtimeCfg.StateDir, "litestream", instanceID))
	return nil
}

func litestreamUnit(instanceID string) string {
	return "pocketcargo-litestream@" + instanceID + ".service"
}

func litestreamConfigPath(instanceID string) string {
	return filepath.Join(litestreamConfigDir, instanceID+".yml")
}

func litestreamEnvPath(instanceID string) string {
	return filepath.Join(litestreamConfigDir, instanceID+".env")
}

func litestreamStateDir(runtimeCfg config.RuntimeConfig, instance config.InstanceConfig) string {
	suffix := "current"
	if instance.DBGenerationID != "" && instance.DBGenerationID != "." && instance.DBGenerationID != ".." && !strings.ContainsAny(instance.DBGenerationID, "/\\\x00\r\n") {
		suffix = "generation-" + instance.DBGenerationID
	} else if instance.DBGenerationNo > 0 {
		suffix = fmt.Sprintf("g%d", instance.DBGenerationNo)
	}
	return filepath.Join(runtimeCfg.StateDir, "litestream", instance.InstanceID, suffix)
}

func renderLitestreamConfig(instance config.InstanceConfig, runtimeCfg config.RuntimeConfig, storage config.StorageConfig) (string, error) {
	replica := map[string]any{
		"url":           fmt.Sprintf("s3://%s/%s", storage.Bucket, strings.TrimPrefix(storage.ObjectPrefix, "/")),
		"sync-interval": instance.Litestream.SyncInterval,
	}
	if strings.TrimSpace(storage.Endpoint) != "" {
		replica["endpoint"] = storage.Endpoint
	}
	if strings.TrimSpace(storage.Region) != "" {
		replica["region"] = storage.Region
	}
	if storage.ForcePathStyle {
		replica["force-path-style"] = true
	}

	doc := map[string]any{
		"levels": []map[string]any{
			{"interval": instance.Litestream.Level1Interval},
			{"interval": instance.Litestream.Level2Interval},
			{"interval": instance.Litestream.Level3Interval},
		},
		"l0-retention":                instance.Litestream.L0Retention,
		"l0-retention-check-interval": instance.Litestream.L0RetentionCheckInterval,
		"snapshot": map[string]any{
			"interval":  instance.Litestream.SnapshotInterval,
			"retention": instance.Litestream.SnapshotRetention,
		},
		"dbs": []map[string]any{
			{
				"path":      instance.DBPath,
				"meta-path": litestreamStateDir(runtimeCfg, instance),
				"replica":   replica,
			},
		},
	}
	return toYAML(doc), nil
}

func renderLitestreamEnv(storage config.StorageConfig) string {
	lines := []string{}
	if strings.TrimSpace(storage.AccessKey) != "" {
		lines = append(lines, "AWS_ACCESS_KEY_ID="+storage.AccessKey)
	}
	if strings.TrimSpace(storage.SecretKey) != "" {
		lines = append(lines, "AWS_SECRET_ACCESS_KEY="+storage.SecretKey)
	}
	if strings.TrimSpace(storage.Region) != "" {
		lines = append(lines, "AWS_REGION="+storage.Region)
		lines = append(lines, "AWS_DEFAULT_REGION="+storage.Region)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func restartOrEnableUnit(unit string, changed bool) error {
	if _, err := runCommand("systemctl", "is-active", unit); err == nil {
		if !changed {
			return nil
		}
		if _, err := runCommand("systemctl", "restart", unit); err != nil {
			return fmt.Errorf("restart litestream unit %s: %w", unit, err)
		}
		return nil
	}
	if _, err := runCommand("systemctl", "enable", "--now", unit); err != nil {
		return fmt.Errorf("enable litestream unit %s: %w", unit, err)
	}
	return nil
}

func runCommand(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func toYAML(data any) string {
	switch value := data.(type) {
	case map[string]any:
		return yamlMap(value, 0)
	case []map[string]any:
		return yamlSliceFromMaps(value, 0)
	default:
		raw, _ := json.MarshalIndent(value, "", "  ")
		return string(raw) + "\n"
	}
}

func yamlMap(data map[string]any, indent int) string {
	prefix := strings.Repeat(" ", indent)
	var out strings.Builder
	for _, key := range sortedKeys(data) {
		value := data[key]
		switch typed := value.(type) {
		case map[string]any:
			out.WriteString(prefix + key + ":\n")
			out.WriteString(yamlMap(typed, indent+2))
		case []map[string]any:
			out.WriteString(prefix + key + ":\n")
			out.WriteString(yamlSliceFromMaps(typed, indent+2))
		default:
			out.WriteString(prefix + key + ": " + yamlScalar(value) + "\n")
		}
	}
	return out.String()
}

func yamlSliceFromMaps(items []map[string]any, indent int) string {
	prefix := strings.Repeat(" ", indent)
	var out strings.Builder
	for _, item := range items {
		first := true
		for _, key := range sortedKeys(item) {
			value := item[key]
			if first {
				switch typed := value.(type) {
				case map[string]any:
					out.WriteString(prefix + "- " + key + ":\n")
					out.WriteString(yamlMap(typed, indent+4))
				default:
					out.WriteString(prefix + "- " + key + ": " + yamlScalar(value) + "\n")
				}
				first = false
				continue
			}
			switch typed := value.(type) {
			case map[string]any:
				out.WriteString(prefix + "  " + key + ":\n")
				out.WriteString(yamlMap(typed, indent+4))
			default:
				out.WriteString(prefix + "  " + key + ": " + yamlScalar(value) + "\n")
			}
		}
	}
	return out.String()
}

func sortedKeys(data map[string]any) []string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	return keys
}

func yamlScalar(value any) string {
	switch typed := value.(type) {
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case string:
		if typed == "" {
			return "\"\""
		}
		if strings.ContainsAny(typed, ":#{}[],&*?|>%@`\"'") || strings.TrimSpace(typed) != typed {
			raw, _ := json.Marshal(typed)
			return string(raw)
		}
		return typed
	default:
		raw, _ := json.Marshal(typed)
		return string(raw)
	}
}
