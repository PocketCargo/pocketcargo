package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/pocketcargo/pocketcargo/internal/agent/admin"
	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

const (
	migrationSyncDebounceInterval = 3 * time.Second
	migrationSyncStableInterval   = 750 * time.Millisecond
	// Fsnotify events from bind-mounted/container writes are not always reliable
	// across hosts/filesystems, so keep a short periodic reconcile as safety net.
	migrationRescanInterval = 1 * time.Minute
)

type migrationManifest struct {
	Files map[string]migrationManifestEntry `json:"files"`
}

type migrationManifestEntry struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type migrationCandidate struct {
	RelativePath string
	FullPath     string
	Size         int64
}

func (a *Agent) runMigrationSyncLoop(ctx context.Context, inst config.InstanceConfig) {
	dir := strings.TrimSpace(inst.RuntimePaths.MigrationsDir)
	if dir == "" {
		return
	}
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.logger.Printf("instance %s migration sync skipped: migrations dir missing", inst.InstanceID)
			return
		}
		a.logger.Printf("instance %s migration sync stat failed: %v", inst.InstanceID, err)
		return
	}

	manifestPath := a.migrationManifestPath(inst.InstanceID)
	manifest, bootstrapped, err := a.loadOrBootstrapMigrationManifest(inst, manifestPath)
	if err != nil {
		a.logger.Printf("instance %s migration sync bootstrap failed: %v", inst.InstanceID, err)
		a.reportRuntimeSync(ctx, inst.InstanceID, "error", map[string]any{
			"reason": "bootstrap_failed",
			"error":  err.Error(),
		})
		return
	}
	if bootstrapped {
		a.reportRuntimeSync(ctx, inst.InstanceID, "clean", map[string]any{
			"reason":     "baseline_initialized",
			"file_count": len(manifest.Files),
		})
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		a.logger.Printf("instance %s migration watcher disabled: %v", inst.InstanceID, err)
		a.runMigrationRescanOnlyLoop(ctx, inst, manifestPath, manifest)
		return
	}
	defer watcher.Close()

	if err := watcher.Add(dir); err != nil {
		a.logger.Printf("instance %s migration watcher add failed: %v", inst.InstanceID, err)
		a.runMigrationRescanOnlyLoop(ctx, inst, manifestPath, manifest)
		return
	}

	// Always run one reconcile pass on loop startup so we don't rely on
	// watcher events to catch files created while the agent was reloading.
	if a.migrationSyncSuppressed(inst.InstanceID) {
		a.logger.Printf("instance %s migration startup reconcile skipped: sync suppressed", inst.InstanceID)
	} else {
		next, err := a.syncMigrations(ctx, inst, manifestPath, manifest, "startup_rescan", "")
		if err == nil {
			manifest = next
		}
	}

	ticker := time.NewTicker(migrationRescanInterval)
	defer ticker.Stop()

	var debounce <-chan time.Time
	var debounceTimer *time.Timer
	queueScan := func() {
		if debounceTimer == nil {
			debounceTimer = time.NewTimer(migrationSyncDebounceInterval)
			debounce = debounceTimer.C
			return
		}
		if !debounceTimer.Stop() {
			select {
			case <-debounceTimer.C:
			default:
			}
		}
		debounceTimer.Reset(migrationSyncDebounceInterval)
	}

	for {
		select {
		case <-ctx.Done():
			if debounceTimer != nil {
				debounceTimer.Stop()
			}
			return
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if a.migrationSyncSuppressed(inst.InstanceID) {
				continue
			}
			// Some filesystems/container writes may surface as chmod/remove/move-only
			// transitions. Queue a reconcile for any relevant mutation event.
			if event.Has(fsnotify.Create) ||
				event.Has(fsnotify.Write) ||
				event.Has(fsnotify.Rename) ||
				event.Has(fsnotify.Chmod) ||
				event.Has(fsnotify.Remove) {
				queueScan()
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			a.logger.Printf("instance %s migration watcher error: %v", inst.InstanceID, err)
		case <-ticker.C:
			if a.migrationSyncSuppressed(inst.InstanceID) {
				continue
			}
			next, err := a.syncMigrations(ctx, inst, manifestPath, manifest, "periodic_rescan", "")
			if err == nil {
				manifest = next
			}
		case <-debounce:
			debounce = nil
			if a.migrationSyncSuppressed(inst.InstanceID) {
				continue
			}
			next, err := a.syncMigrations(ctx, inst, manifestPath, manifest, "watcher_event", "")
			if err == nil {
				manifest = next
			}
		}
	}
}

func (a *Agent) runMigrationRescanOnlyLoop(ctx context.Context, inst config.InstanceConfig, manifestPath string, manifest migrationManifest) {
	ticker := time.NewTicker(migrationRescanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if a.migrationSyncSuppressed(inst.InstanceID) {
				continue
			}
			next, err := a.syncMigrations(ctx, inst, manifestPath, manifest, "periodic_rescan", "")
			if err == nil {
				manifest = next
			}
		}
	}
}

func (a *Agent) migrationSyncSuppressed(instanceID string) bool {
	if strings.TrimSpace(instanceID) == "" {
		return false
	}
	path := filepath.Join(a.runtime.StateDir, "suppress", instanceID)
	_, err := os.Stat(path)
	return err == nil
}

func (a *Agent) syncMigrations(
	ctx context.Context,
	inst config.InstanceConfig,
	manifestPath string,
	manifest migrationManifest,
	reason string,
	targetVersionID string,
) (migrationManifest, error) {
	if a.migrationSyncSuppressed(inst.InstanceID) {
		return manifest, ErrMigrationSyncSuppressed
	}
	current, err := listMigrationCandidates(inst.RuntimePaths.MigrationsDir)
	if err != nil {
		a.logger.Printf("instance %s migration scan failed: %v", inst.InstanceID, err)
		a.reportRuntimeSync(ctx, inst.InstanceID, "error", map[string]any{
			"reason": reason,
			"error":  err.Error(),
		})
		return manifest, err
	}

	pending := diffMigrationCandidates(manifest, current)
	if len(pending) == 0 {
		if reason == "manual_flush" {
			a.reportRuntimeSync(ctx, inst.InstanceID, "clean", map[string]any{
				"reason":         reason,
				"imported_count": 0,
			})
		}
		return manifest, nil
	}

	a.reportRuntimeSync(ctx, inst.InstanceID, "syncing", map[string]any{
		"reason":        reason,
		"pending_count": len(pending),
	})

	imported := 0
	lastPath := ""
	for _, candidate := range pending {
		entry, raw, err := buildStableMigrationEntry(candidate)
		if err != nil {
			a.logger.Printf("instance %s migration import prepare failed path=%s: %v", inst.InstanceID, candidate.RelativePath, err)
			a.reportRuntimeSync(ctx, inst.InstanceID, "error", map[string]any{
				"reason": reason,
				"path":   candidate.RelativePath,
				"error":  err.Error(),
			})
			return manifest, err
		}
		if currentEntry, ok := manifest.Files[candidate.RelativePath]; ok && currentEntry.SHA256 == entry.SHA256 {
			continue
		}
		if err := a.client.ImportMigration(ctx, inst.InstanceID, admin.MigrationImportRequest{
			Path:            candidate.RelativePath,
			Content:         string(raw),
			Size:            entry.Size,
			SHA256:          entry.SHA256,
			Source:          "runtime_auto_migration",
			TargetVersionID: targetVersionID,
		}); err != nil {
			a.logger.Printf("instance %s migration import failed path=%s: %v", inst.InstanceID, candidate.RelativePath, err)
			a.reportRuntimeSync(ctx, inst.InstanceID, "error", map[string]any{
				"reason": reason,
				"path":   candidate.RelativePath,
				"error":  err.Error(),
			})
			return manifest, err
		}
		manifest.Files[candidate.RelativePath] = entry
		imported++
		lastPath = candidate.RelativePath
	}

	if imported == 0 {
		return manifest, nil
	}
	if err := saveMigrationManifest(manifestPath, manifest); err != nil {
		a.logger.Printf("instance %s migration manifest save failed: %v", inst.InstanceID, err)
		a.reportRuntimeSync(ctx, inst.InstanceID, "error", map[string]any{
			"reason": reason,
			"error":  err.Error(),
		})
		return manifest, err
	}

	a.reportRuntimeSync(ctx, inst.InstanceID, "clean", map[string]any{
		"reason":         reason,
		"imported_count": imported,
		"last_path":      lastPath,
	})
	return manifest, nil
}

func (a *Agent) reportRuntimeSync(ctx context.Context, instanceID, status string, details map[string]any) {
	payload := admin.RuntimeSyncStatusRequest{
		Status:  status,
		Details: details,
	}
	if status == "clean" {
		payload.LastRuntimeSyncAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := a.client.UpdateRuntimeSyncStatus(ctx, instanceID, payload); err != nil {
		a.logger.Printf("instance %s runtime sync status update failed: %v", instanceID, err)
	}
}

func (a *Agent) loadOrBootstrapMigrationManifest(inst config.InstanceConfig, manifestPath string) (migrationManifest, bool, error) {
	manifest, err := loadMigrationManifest(manifestPath)
	if err == nil {
		return manifest, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return migrationManifest{}, false, err
	}

	current, err := listMigrationCandidates(inst.RuntimePaths.MigrationsDir)
	if err != nil {
		return migrationManifest{}, false, err
	}
	manifest = migrationManifest{Files: map[string]migrationManifestEntry{}}

	adminManifest, err := a.client.GetMigrationManifest(a.runCtx, inst.InstanceID)
	if err != nil {
		return migrationManifest{}, false, fmt.Errorf("get admin migration manifest: %w", err)
	}
	adminFiles := map[string]migrationManifestEntry{}
	for _, item := range adminManifest.Items {
		path := strings.TrimSpace(item.Path)
		if path == "" {
			continue
		}
		adminFiles[path] = migrationManifestEntry{
			SHA256: strings.ToLower(strings.TrimSpace(item.SHA256)),
			Size:   item.Size,
		}
	}

	for _, candidate := range current {
		entry, raw, err := buildStableMigrationEntry(candidate)
		if err != nil {
			return migrationManifest{}, false, err
		}
		if existing, ok := adminFiles[candidate.RelativePath]; ok && existing.SHA256 == entry.SHA256 && existing.Size == entry.Size {
			manifest.Files[candidate.RelativePath] = entry
			continue
		}
		if err := a.client.ImportMigration(a.runCtx, inst.InstanceID, admin.MigrationImportRequest{
			Path:    candidate.RelativePath,
			Content: string(raw),
			Size:    entry.Size,
			SHA256:  entry.SHA256,
			Source:  "runtime_auto_migration",
		}); err != nil {
			return migrationManifest{}, false, fmt.Errorf("bootstrap import %s: %w", candidate.RelativePath, err)
		}
		manifest.Files[candidate.RelativePath] = entry
	}
	if err := saveMigrationManifest(manifestPath, manifest); err != nil {
		return migrationManifest{}, false, err
	}
	return manifest, true, nil
}

func (a *Agent) migrationManifestPath(instanceID string) string {
	return filepath.Join(a.runtime.StateDir, "migrations", instanceID+".json")
}

func loadMigrationManifest(path string) (migrationManifest, error) {
	var manifest migrationManifest
	raw, err := os.ReadFile(path)
	if err != nil {
		return migrationManifest{}, err
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return migrationManifest{}, err
	}
	if manifest.Files == nil {
		manifest.Files = map[string]migrationManifestEntry{}
	}
	return manifest, nil
}

func saveMigrationManifest(path string, manifest migrationManifest) error {
	if manifest.Files == nil {
		manifest.Files = map[string]migrationManifestEntry{}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o600)
}

func listMigrationCandidates(root string) ([]migrationCandidate, error) {
	var out []migrationCandidate
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out = append(out, migrationCandidate{
			RelativePath: filepath.ToSlash(filepath.Join("pb_migrations", rel)),
			FullPath:     path,
			Size:         info.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].RelativePath < out[j].RelativePath
	})
	return out, nil
}

func diffMigrationCandidates(manifest migrationManifest, candidates []migrationCandidate) []migrationCandidate {
	if manifest.Files == nil {
		manifest.Files = map[string]migrationManifestEntry{}
	}
	pending := make([]migrationCandidate, 0)
	for _, candidate := range candidates {
		entry, ok := manifest.Files[candidate.RelativePath]
		if !ok || entry.Size != candidate.Size {
			pending = append(pending, candidate)
		}
	}
	return pending
}

func buildStableMigrationEntry(candidate migrationCandidate) (migrationManifestEntry, []byte, error) {
	for attempt := 0; attempt < 6; attempt++ {
		info1, err := os.Stat(candidate.FullPath)
		if err != nil {
			return migrationManifestEntry{}, nil, err
		}
		time.Sleep(migrationSyncStableInterval)
		info2, err := os.Stat(candidate.FullPath)
		if err != nil {
			return migrationManifestEntry{}, nil, err
		}
		if info1.Size() != info2.Size() || !info1.ModTime().Equal(info2.ModTime()) {
			continue
		}
		raw, err := os.ReadFile(candidate.FullPath)
		if err != nil {
			return migrationManifestEntry{}, nil, err
		}
		sum := sha256.Sum256(raw)
		return migrationManifestEntry{
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(raw)),
		}, raw, nil
	}
	return migrationManifestEntry{}, nil, fmt.Errorf("file did not reach stable state: %s", candidate.RelativePath)
}
