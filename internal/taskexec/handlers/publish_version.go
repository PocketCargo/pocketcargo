package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/releaseimage"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// PublishVersionHandler synchronizes the active version's artifacts, the
// active db_generation's data.db, and the active storage_snapshot's tarball
// to per-resource directories on the host, then chains a restart/start task
// when the instance is running so the container picks up the new mounts.
//
// Directory layout on the host (computed via instanceruntime helpers):
//
//	/opt/pocketcargo/instances/<iid>/
//	  versions/<vid>/{pb_hooks,pb_migrations}/...
//	  versions/<vid>/.env
//	  generations/<gid>/data.db
//	  snapshots/<sid>/storage/...   (extracted from the uploaded tarball)
type PublishVersionHandler struct {
	services service.Services
}

func NewPublishVersionHandler(services service.Services) Handler {
	return PublishVersionHandler{services: services}
}

func (h PublishVersionHandler) Type() domain.TaskType {
	return domain.TaskTypePublishVersion
}

func (h PublishVersionHandler) Handle(ctx context.Context, task *domain.Task) (resultErr error) {
	if task == nil || task.InstanceID == "" {
		return nil
	}
	if h.services.Instances == nil || h.services.App == nil {
		return nil
	}
	defer func() {
		if resultErr == nil || task.RetryCount < task.MaxRetries || ctx.Err() != nil {
			return
		}
		instance, _, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
		if err != nil || instance == nil || instance.RetentionState == domain.RetentionStateDeleted {
			return
		}
		target, _ := task.Payload["version_id"].(string)
		previous, _ := task.Payload["previous_version_id"].(string)
		if instance.CurrentVersionID == target || instance.CurrentVersionID == previous {
			saveInstanceRuntimeError(ctx, h.services, instance, resultErr)
		}
	}()
	if managed, _ := task.Payload["managed_image_release"].(bool); managed {
		if err := h.prepareImageRelease(ctx, task); err != nil {
			// Keep the instance reserved while the executor retries. Only a
			// terminal failure unlocks it for an explicit retry or rollback.
			if task.RetryCount >= task.MaxRetries {
				if instance, _, loadErr := loadInstanceAndHost(ctx, h.services, task.InstanceID); loadErr == nil {
					saveInstanceRuntimeError(ctx, h.services, instance, err)
				}
			}
			return err
		}
	}

	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil {
		return nil
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		return nil
	}
	if host == nil {
		return errors.New("publish_version: host is required")
	}
	if versionID, _ := task.Payload["version_id"].(string); versionID != "" && versionID != instance.CurrentVersionID {
		return errors.New("publish task no longer matches the current release")
	}
	if instance.CurrentVersionID != "" && instance.ImageDigest == "" {
		version, err := h.services.App.FindRecordById("instance_versions", instance.CurrentVersionID)
		if err != nil {
			return err
		}
		digest := version.GetString("image_digest")
		if digest == "" {
			digest, err = releaseimage.Current(ctx, host, instance.ContainerID, version.GetString("image"))
			if err != nil {
				saveInstanceRuntimeError(ctx, h.services, instance, err)
				return err
			}
			version.Set("image_digest", digest)
			if err := h.services.App.Save(version); err != nil {
				return err
			}
		}
		instance.ImageDigest = digest
		if err := h.services.Instances.SaveInstance(ctx, instance); err != nil {
			return err
		}
	}

	op, err := hostfs.ForHost(host)
	if err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}

	// queueInstanceActionTask flipped instance.Status to `migrating` before
	// enqueueing this task. Recover the pre-migrating status from payload so
	// we can decide whether to chain start_instance and what steady state to
	// restore on completion.
	prevStatusRaw, _ := task.Payload["prev_status"].(string)
	prevStatus := domain.InstanceStatus(strings.TrimSpace(prevStatusRaw))
	if prevStatus == "" {
		prevStatus = domain.InstanceStatusStopped
	}

	if err := h.syncVersion(ctx, op, instance); err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}
	if err := h.syncGeneration(ctx, op, instance); err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}
	if err := h.syncSnapshot(ctx, op, instance); err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}

	// Compute the per-version container name and update instance.ContainerID.
	// The previous container (if any) is stopped to free the port; it stays
	// in `docker ps -a` (not removed) so users can roll back by starting it
	// back up. Retention/cleanup of orphaned containers is Phase 5b.
	previousContainerID := strings.TrimSpace(instance.ContainerID)
	newContainerID, err := h.resolveVersionedContainerID(ctx, instance)
	if err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}
	if newContainerID != "" && newContainerID != previousContainerID {
		if previousContainerID != "" && prevStatus == domain.InstanceStatusRunning {
			// Best-effort stop: if it doesn't exist or is already stopped the
			// command exits non-zero but we don't care. Wrap with || true.
			stopCmd := fmt.Sprintf("docker stop %s || true", shellescape.Quote(previousContainerID))
			if err := op.RunHostCommand(ctx, stopCmd); err != nil {
				saveInstanceRuntimeError(ctx, h.services, instance, fmt.Errorf("stop previous container: %w", err))
				return err
			}
		}
		instance.ContainerID = newContainerID
		if err := h.services.Instances.SaveInstance(ctx, instance); err != nil {
			return fmt.Errorf("update instance.container_id: %w", err)
		}
	}

	versionID, _ := task.Payload["version_id"].(string)
	instance.ReleasePrepared = true
	if err := h.services.Instances.SaveInstance(ctx, instance); err != nil {
		return err
	}

	// Chain start_instance only when the instance was running before the
	// publish; stopped instances stay stopped and the next manual start
	// picks up the new mounts. Either way restore the steady-state status
	// — the API set it to `migrating` before queuing us, and only the
	// chained start_instance would otherwise clear it.
	chainStart := prevStatus == domain.InstanceStatusRunning
	if !chainStart {
		instance.Status = domain.InstanceStatusStopped
		if err := h.services.Instances.SaveInstance(ctx, instance); err != nil {
			return fmt.Errorf("reset instance.status after publish: %w", err)
		}
	}
	if chainStart {
		// After the previous container is stopped and instance.ContainerID
		// points at the new versioned name, start_instance will go through
		// the "else" branch of dockerStartOrRunCommand and `docker run` a
		// fresh container.
		next := &domain.Task{
			Type:       domain.TaskTypeStartInstance,
			Status:     domain.TaskStatusPending,
			InstanceID: instance.ID,
			GroupID:    task.GroupID,
			HostID:     task.HostID,
			MaxRetries: 3,
			Payload: map[string]any{
				"reason":     "publish_version_start",
				"version_id": versionID,
			},
		}
		if err := h.services.Tasks.SaveTask(ctx, next); err != nil {
			return fmt.Errorf("queue runtime action after publish: %w", err)
		}
	}

	// Best-effort retention sweep regardless of instance state: each publish
	// can produce new archived rows / orphan directories that should be
	// cleaned up. Failures here do not block publish — the prune task is
	// idempotent and will catch up on the next run.
	prune := &domain.Task{
		Type:       domain.TaskTypePruneOldVersions,
		Status:     domain.TaskStatusPending,
		InstanceID: instance.ID,
		GroupID:    task.GroupID,
		HostID:     task.HostID,
		MaxRetries: 1,
		Payload: map[string]any{
			"reason":     "publish_version_retention",
			"version_id": versionID,
		},
	}
	_ = h.services.Tasks.SaveTask(ctx, prune)
	return nil
}

// resolveVersionedContainerID returns the deterministic container name for
// the instance's current (version, generation, snapshot) triple. As a side
// effect it records paired_generation and paired_storage_snapshot on the
// version row so a later rollback can restore all three pointers together.
// Returns empty string only if the instance has never been published (no
// active version yet); callers should fall back to the legacy default.
func (h PublishVersionHandler) resolveVersionedContainerID(ctx context.Context, instance *domain.Instance) (string, error) {
	versionID := strings.TrimSpace(instance.CurrentVersionID)
	if versionID == "" {
		return "", nil
	}
	app := h.services.App
	versionRec, err := app.FindRecordById("instance_versions", versionID)
	if err != nil || versionRec == nil {
		return "", nil
	}
	versionNo := versionRec.GetInt("version_no")

	generationNo := 0
	if gid := strings.TrimSpace(instance.CurrentGeneration); gid != "" {
		if rec, err := app.FindRecordById("db_generations", gid); err == nil && rec != nil {
			generationNo = rec.GetInt("generation_no")
		}
	}
	snapshotNo := 0
	if sid := strings.TrimSpace(instance.CurrentStorageSnapshot); sid != "" {
		if rec, err := app.FindRecordById("storage_snapshots", sid); err == nil && rec != nil {
			snapshotNo = rec.GetInt("snapshot_no")
		}
	}

	// Persist the pairing so rollback can reconstruct the full triple from
	// just a target_version_id later. Idempotent — repeated publishes of the
	// same version (shouldn't happen normally) overwrite with the same values.
	if !versionRec.GetBool("recovery_ready") {
		versionRec.Set("paired_generation", strings.TrimSpace(instance.CurrentGeneration))
		versionRec.Set("paired_storage_snapshot", strings.TrimSpace(instance.CurrentStorageSnapshot))
	}
	if err := app.SaveWithContext(ctx, versionRec); err != nil {
		return "", fmt.Errorf("persist version pairing: %w", err)
	}

	return instanceruntime.ContainerName(instance.ID, versionNo, generationNo, snapshotNo), nil
}

func (h PublishVersionHandler) syncVersion(ctx context.Context, op hostfs.Operator, instance *domain.Instance) error {
	versionID := strings.TrimSpace(instance.CurrentVersionID)
	if versionID == "" {
		return nil
	}
	app := h.services.App
	versionDir := op.Layout().VersionDir(instance.ID, versionID)

	// version_artifacts (hooks, migrations) -> versions/<vid>/<target_path>
	links, err := listVersionArtifactLinks(ctx, app, versionID)
	if err != nil {
		return err
	}
	for _, link := range links {
		artifactID := strings.TrimSpace(link.GetString("artifact"))
		targetPath := strings.TrimSpace(link.GetString("target_path"))
		if artifactID == "" || targetPath == "" {
			continue
		}
		artifact, err := app.FindRecordById("artifacts", artifactID)
		if err != nil || artifact == nil || artifact.GetBool("is_deleted") {
			continue
		}
		content, err := readArtifactBytes(app, artifact)
		if err != nil {
			return fmt.Errorf("read artifact %s: %w", artifactID, err)
		}
		dest := path.Join(versionDir, targetPath)
		if err := op.WriteFile(ctx, dest, content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dest, err)
		}
	}

	// version_envs -> versions/<vid>/.env (KEY=VALUE one per line)
	envs, err := listVersionEnvRows(ctx, app, versionID)
	if err != nil {
		return err
	}
	envContent, err := renderEnvFile(envs)
	if err != nil {
		return err
	}
	envPath := op.Layout().VersionEnvFile(instance.ID, versionID)
	if err := op.WriteFile(ctx, envPath, []byte(envContent), 0o600); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	return nil
}

func (h PublishVersionHandler) syncGeneration(ctx context.Context, op hostfs.Operator, instance *domain.Instance) error {
	gid := strings.TrimSpace(instance.CurrentGeneration)
	if gid == "" {
		return nil
	}
	app := h.services.App
	gen, err := app.FindRecordById("db_generations", gid)
	if err != nil || gen == nil {
		return nil
	}
	artifactID := strings.TrimSpace(gen.GetString("source_artifact"))
	if artifactID == "" {
		// Generation has no uploaded artifact (e.g. source=initial / backup /
		// restore). Runtime is responsible for staging the file via other
		// means (restore task already does that), so skip here.
		return nil
	}
	artifact, err := app.FindRecordById("artifacts", artifactID)
	if err != nil || artifact == nil {
		return nil
	}
	content, err := readArtifactBytes(app, artifact)
	if err != nil {
		return fmt.Errorf("read db artifact: %w", err)
	}
	dbPath := op.Layout().GenerationDBPath(instance.ID, gid)
	seedPath := dbPath + ".seed"
	if err := op.WriteFile(ctx, seedPath, content, 0o644); err != nil {
		return fmt.Errorf("write data.db: %w", err)
	}
	// Uploaded DB artifacts seed a generation once. Publishing new hooks or
	// an image must never replace the database that has since received writes.
	if err := op.RunCommand(ctx, fmt.Sprintf("if test ! -e %s; then mv %s %s; else rm -f %s; fi", shellescape.Quote(dbPath), shellescape.Quote(seedPath), shellescape.Quote(dbPath), shellescape.Quote(seedPath))); err != nil {
		return err
	}
	return nil
}

func (h PublishVersionHandler) syncSnapshot(ctx context.Context, op hostfs.Operator, instance *domain.Instance) error {
	sid := strings.TrimSpace(instance.CurrentStorageSnapshot)
	if sid == "" {
		return nil
	}
	app := h.services.App
	snap, err := app.FindRecordById("storage_snapshots", sid)
	if err != nil || snap == nil {
		return nil
	}
	artifactID := strings.TrimSpace(snap.GetString("source_artifact"))
	if artifactID == "" {
		return nil
	}
	artifact, err := app.FindRecordById("artifacts", artifactID)
	if err != nil || artifact == nil {
		return nil
	}
	content, err := readArtifactBytes(app, artifact)
	if err != nil {
		return fmt.Errorf("read snapshot artifact: %w", err)
	}
	snapDir := op.Layout().SnapshotDir(instance.ID, sid)
	storageDir := op.Layout().SnapshotStorageDir(instance.ID, sid)
	tarballPath := path.Join(snapDir, "storage.tar.gz")
	if err := op.WriteFile(ctx, tarballPath, content, 0o644); err != nil {
		return fmt.Errorf("write storage tarball: %w", err)
	}
	// Seed only an absent/empty storage directory, never attachments written
	// by a running application. Extract in a temporary directory so retries
	// cannot mistake a partially extracted archive for live application data.
	marker := path.Join(snapDir, ".pc-materialized")
	temporary := path.Join(snapDir, ".pc-extract")
	cmd := fmt.Sprintf(
		"set -eu; if test ! -e %s; then if test ! -d %s || test -z \"$(ls -A %s)\"; then rm -rf %s; mkdir -p %s; tar xzf %s -C %s; test -d %s; if test -d %s; then rmdir %s; fi; mv %s %s; rm -rf %s; fi; touch %s; fi",
		shellescape.Quote(marker), shellescape.Quote(storageDir), shellescape.Quote(storageDir), shellescape.Quote(temporary), shellescape.Quote(temporary), shellescape.Quote(tarballPath), shellescape.Quote(temporary), shellescape.Quote(path.Join(temporary, "storage")), shellescape.Quote(storageDir), shellescape.Quote(storageDir), shellescape.Quote(path.Join(temporary, "storage")), shellescape.Quote(storageDir), shellescape.Quote(temporary), shellescape.Quote(marker),
	)
	if err := op.RunCommand(ctx, cmd); err != nil {
		return fmt.Errorf("extract storage tarball: %w", err)
	}
	return nil
}

func listVersionArtifactLinks(ctx context.Context, app pbcore.App, versionID string) ([]*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery("version_artifacts").
		AndWhere(dbx.HashExp{"version_artifacts.version": versionID})
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func listVersionEnvRows(ctx context.Context, app pbcore.App, versionID string) ([]*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery("version_envs").
		AndWhere(dbx.HashExp{"version_envs.version": versionID}).
		OrderBy("version_envs.env_key ASC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func renderEnvFile(rows []*pbcore.Record) (string, error) {
	if len(rows) == 0 {
		return "", nil
	}
	// Secrets are stored AES-GCM-encrypted with the `enc:v1:` prefix. The host
	// docker container needs the plaintext via --env-file, so decrypt them
	// here. Non-secret values pass through unchanged (codec.Decrypt is a
	// no-op on values without the prefix).
	codec := secretcodec.New(os.Getenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"))
	var b strings.Builder
	for _, row := range rows {
		if row == nil {
			continue
		}
		key := strings.TrimSpace(row.GetString("env_key"))
		if key == "" {
			continue
		}
		value := row.GetString("env_value")
		if row.GetBool("is_secret") {
			decrypted, err := codec.Decrypt(value)
			if err != nil {
				return "", fmt.Errorf("decrypt env %s: %w", key, err)
			}
			value = decrypted
		}
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(value)
		b.WriteString("\n")
	}
	return b.String(), nil
}

// readArtifactBytes loads the binary content of an artifact's FileField from
// PocketBase storage. The FileField stores a single filename; the full file
// key is record.BaseFilesPath() + "/" + filename.
func readArtifactBytes(app pbcore.App, artifact *pbcore.Record) ([]byte, error) {
	if artifact == nil {
		return nil, errors.New("artifact is nil")
	}
	filename := strings.TrimSpace(artifact.GetString("file"))
	if filename == "" {
		return nil, errors.New("artifact file field is empty")
	}
	fsys, err := app.NewFilesystem()
	if err != nil {
		return nil, err
	}
	defer fsys.Close()
	fileKey := path.Join(artifact.BaseFilesPath(), filename)
	reader, err := fsys.GetReader(fileKey)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", fileKey, err)
	}
	defer reader.Close()
	return io.ReadAll(reader)
}
