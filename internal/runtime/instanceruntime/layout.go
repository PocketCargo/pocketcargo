package instanceruntime

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

// Layout resolves host paths without consulting the controller's environment.
// Paths are interpreted on the target host, including when using SSH.
type Layout struct{ Root string }

func LayoutForHost(host *domain.Host) (Layout, error) {
	if host == nil {
		return Layout{}, errors.New("host is required for runtime paths")
	}
	if host.RuntimeProfile == nil {
		return Layout{Root: RootDir()}, nil
	}
	if err := hostruntime.Validate(host.RuntimeProfile); err != nil {
		return Layout{}, err
	}
	return Layout{Root: host.RuntimeProfile.InstanceRoot}, nil
}

func (l Layout) ForInstance(instanceID string) Paths {
	root := filepath.Join(l.Root, strings.TrimSpace(instanceID))
	runtime := filepath.Join(root, "runtime")
	data := filepath.Join(root, "data")
	return Paths{RootDir: l.Root, InstanceRoot: root, RuntimeDir: runtime, HooksDir: filepath.Join(runtime, "pb_hooks"), MigrationsDir: filepath.Join(runtime, "pb_migrations"), DataDir: data, StorageDir: filepath.Join(data, "storage"), DBPath: filepath.Join(data, "data.db")}
}
func (l Layout) VersionDir(instanceID, versionID string) string {
	return filepath.Join(l.Root, strings.TrimSpace(instanceID), "versions", strings.TrimSpace(versionID))
}
func (l Layout) VersionEnvFile(instanceID, versionID string) string {
	return filepath.Join(l.VersionDir(instanceID, versionID), ".env")
}
func (l Layout) GenerationDir(instanceID, generationID string) string {
	return filepath.Join(l.Root, strings.TrimSpace(instanceID), "generations", strings.TrimSpace(generationID))
}
func (l Layout) GenerationDBPath(instanceID, generationID string) string {
	return filepath.Join(l.GenerationDir(instanceID, generationID), "data.db")
}
func (l Layout) SnapshotDir(instanceID, snapshotID string) string {
	return filepath.Join(l.Root, strings.TrimSpace(instanceID), "snapshots", strings.TrimSpace(snapshotID))
}
func (l Layout) SnapshotStorageDir(instanceID, snapshotID string) string {
	return filepath.Join(l.SnapshotDir(instanceID, snapshotID), "storage")
}
func (l Layout) ForPointers(instanceID, versionID, generationID, snapshotID string) Paths {
	paths := l.ForInstance(instanceID)
	if versionID != "" {
		paths.HooksDir = filepath.Join(l.VersionDir(instanceID, versionID), "pb_hooks")
		paths.MigrationsDir = filepath.Join(l.VersionDir(instanceID, versionID), "pb_migrations")
	}
	if generationID != "" {
		paths.DataDir = l.GenerationDir(instanceID, generationID)
		paths.DBPath = l.GenerationDBPath(instanceID, generationID)
	}
	if snapshotID != "" {
		paths.StorageDir = l.SnapshotStorageDir(instanceID, snapshotID)
	}
	return paths
}
