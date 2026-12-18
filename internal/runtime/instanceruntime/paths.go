package instanceruntime

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/settings"
)

// ContainerName returns the deterministic Docker container name for a given
// (instance, version, generation, snapshot) tuple. The full triple uniquely
// identifies the bind-mount combination baked into a `docker run`, so each
// distinct combination gets its own container. Publishes that change only
// some of the three dimensions still produce a new container name (because
// version_no always bumps on publish), keeping rollback targets distinct.
//
// Format:
//
//	pc-<inst_id[:12]>            — instance never published
//	pc-<inst_id[:12]>-v<N>       — version only
//	pc-<inst_id[:12]>-v<N>-g<M>  — version + generation
//	pc-<inst_id[:12]>-v<N>-s<K>  — version + snapshot only
//	pc-<inst_id[:12]>-v<N>-g<M>-s<K> — all three
//
// Zero/negative numbers omit the corresponding suffix.
func ContainerName(instanceID string, versionNo, generationNo, snapshotNo int) string {
	short := strings.TrimSpace(instanceID)
	if short == "" {
		return ""
	}
	if len(short) > 12 {
		short = short[:12]
	}
	name := "pc-" + short
	if versionNo > 0 {
		name += fmt.Sprintf("-v%d", versionNo)
	}
	if generationNo > 0 {
		name += fmt.Sprintf("-g%d", generationNo)
	}
	if snapshotNo > 0 {
		name += fmt.Sprintf("-s%d", snapshotNo)
	}
	return name
}

const defaultRootDir = "/opt/pocketcargo/instances"

type Paths struct {
	RootDir       string
	InstanceRoot  string
	RuntimeDir    string
	HooksDir      string
	MigrationsDir string
	DataDir       string
	StorageDir    string
	DBPath        string
}

func RootDir() string {
	if value := strings.TrimSpace(settings.Get(settings.KeyRuntimeInstanceRootDir)); value != "" {
		return value
	}
	return defaultRootDir
}

func ForInstance(instanceID string) Paths {
	return (Layout{Root: RootDir()}).ForInstance(instanceID)
}

// VersionDir returns the per-version directory on the host where artifact
// files (pb_hooks, pb_migrations, .env) for a specific version are staged.
// Layout: <RootDir>/<instanceID>/versions/<versionID>/{pb_hooks,pb_migrations,.env}
func VersionDir(instanceID, versionID string) string {
	return (Layout{Root: RootDir()}).VersionDir(instanceID, versionID)
}

// VersionHooksDir / VersionMigrationsDir / VersionEnvFile expose the well-known
// sub-paths used by publish_version task and the docker mount commands.
func VersionHooksDir(instanceID, versionID string) string {
	return filepath.Join(VersionDir(instanceID, versionID), "pb_hooks")
}

func VersionMigrationsDir(instanceID, versionID string) string {
	return filepath.Join(VersionDir(instanceID, versionID), "pb_migrations")
}

func VersionEnvFile(instanceID, versionID string) string {
	return (Layout{Root: RootDir()}).VersionEnvFile(instanceID, versionID)
}

// GenerationDir returns the per-generation directory containing data.db
// (and runtime-created auxiliary.db / WAL files). Mounted as /pb/pb_data
// inside the container.
// Layout: <RootDir>/<instanceID>/generations/<generationID>/
func GenerationDir(instanceID, generationID string) string {
	return (Layout{Root: RootDir()}).GenerationDir(instanceID, generationID)
}

// GenerationDBPath is the absolute path of data.db inside a generation dir.
func GenerationDBPath(instanceID, generationID string) string {
	return (Layout{Root: RootDir()}).GenerationDBPath(instanceID, generationID)
}

// ForPointers resolves the same active paths used by the container mounts.
func ForPointers(instanceID, versionID, generationID, snapshotID string) Paths {
	return (Layout{Root: RootDir()}).ForPointers(instanceID, versionID, generationID, snapshotID)
}

// SnapshotDir returns the per-snapshot directory whose `storage` sub-dir is
// mounted as /pb/pb_data/storage (overriding the generation dir's storage).
// Layout: <RootDir>/<instanceID>/snapshots/<snapshotID>/storage/
func SnapshotDir(instanceID, snapshotID string) string {
	return (Layout{Root: RootDir()}).SnapshotDir(instanceID, snapshotID)
}

// SnapshotStorageDir is the storage sub-dir of a snapshot, which is the target
// of tarball extraction and the source of the storage bind mount.
func SnapshotStorageDir(instanceID, snapshotID string) string {
	return (Layout{Root: RootDir()}).SnapshotStorageDir(instanceID, snapshotID)
}
