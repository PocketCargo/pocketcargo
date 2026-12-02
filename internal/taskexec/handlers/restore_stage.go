package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

func (h RestoreInstanceHandler) restoreStaged(ctx context.Context, task *domain.Task) error {
	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil || instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		return nil
	}
	if host == nil || h.services.App == nil || h.services.Tasks == nil {
		return errors.New("restore requires a host, app and task service")
	}
	if done, _ := task.Payload["restore_committed"].(bool); done {
		if instance.CurrentGeneration != stringFromPayload(task.Payload, "restore_generation_id") || instance.CurrentStorageSnapshot != stringFromPayload(task.Payload, "restore_snapshot_id") {
			return errors.New("committed restore is no longer current")
		}
		if err := syncRestoredAgent(ctx, host, instance); err != nil {
			return err
		}
		instance.Status = domain.InstanceStatusStopped
		instance.RetentionState = domain.RetentionStateStopped
		instance.LastErrorMessage = ""
		return h.services.Instances.SaveInstance(ctx, instance)
	}
	sourceType := strings.ToLower(strings.TrimSpace(stringFromPayload(task.Payload, "source_type")))
	if sourceType == "" {
		sourceType = "daily_full"
	}
	source, err := h.validateRestoreSource(ctx, sourceType, task.Payload)
	if err != nil {
		return err
	}
	if source.backup != nil {
		group, err := h.services.Groups.GetGroup(ctx, instance.GroupID)
		if err != nil {
			return err
		}
		if source.backup.UserID == "" || source.backup.UserID != group.UserID {
			return errors.New("restore backup belongs to another owner")
		}
	}
	op, err := hostfs.ForHost(host)
	if err != nil {
		return err
	}
	if host.RuntimeProfile != nil {
		runner, err := hostruntime.New(host)
		if err != nil {
			return err
		}
		running, err := runner.Docker(ctx, "ps", "-q", "--filter", "label=pc.instance_id="+instance.ID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(running.Stdout)) != "" {
			return errors.New("stop instance containers before restoring data")
		}
	}
	if task.Payload == nil {
		task.Payload = map[string]any{}
	}
	if stringFromPayload(task.Payload, "restore_generation_id") == "" {
		task.Payload["restore_generation_id"] = security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
		task.Payload["restore_snapshot_id"] = security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
		task.Payload["restore_previous_generation"] = instance.CurrentGeneration
		task.Payload["restore_previous_snapshot"] = instance.CurrentStorageSnapshot
		task.Payload["restore_previous_version"] = instance.CurrentVersionID
		task.Payload["restore_group"] = instance.GroupID
		task.Payload["restore_host"] = host.ID
		task.Payload["restore_root"] = op.Layout().Root
		if err = h.services.Tasks.SaveTask(ctx, task); err != nil {
			return err
		}
	}
	if instance.CurrentGeneration != stringFromPayload(task.Payload, "restore_previous_generation") || instance.CurrentStorageSnapshot != stringFromPayload(task.Payload, "restore_previous_snapshot") || instance.CurrentVersionID != stringFromPayload(task.Payload, "restore_previous_version") || instance.GroupID != stringFromPayload(task.Payload, "restore_group") || host.ID != stringFromPayload(task.Payload, "restore_host") || op.Layout().Root != stringFromPayload(task.Payload, "restore_root") {
		return errors.New("instance or host changed before restore preparation")
	}
	target := *instance
	target.CurrentGeneration = stringFromPayload(task.Payload, "restore_generation_id")
	target.CurrentStorageSnapshot = stringFromPayload(task.Payload, "restore_snapshot_id")
	if target.CurrentGeneration == instance.CurrentGeneration || target.CurrentStorageSnapshot == instance.CurrentStorageSnapshot {
		return errors.New("restore target must not reuse current data")
	}
	for collection, id := range map[string]string{"db_generations": target.CurrentGeneration, "storage_snapshots": target.CurrentStorageSnapshot} {
		if len(id) != 15 || strings.ContainsAny(id, "/\\.\x00") {
			return errors.New("invalid reserved restore target")
		}
		if _, err := h.services.App.FindRecordById(collection, id); err == nil {
			return errors.New("reserved restore target already exists")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	paths := op.Layout().ForPointers(instance.ID, instance.CurrentVersionID, target.CurrentGeneration, target.CurrentStorageSnapshot)
	cleanup := func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = op.RunCommand(cleanupCtx, "rm -rf -- "+shellescape.Quote(paths.DataDir)+" "+shellescape.Quote(op.Layout().SnapshotDir(instance.ID, target.CurrentStorageSnapshot)))
	}
	// A retry only removes its own reserved, uncommitted directories.
	cleanup()
	committed := false
	defer func() {
		if !committed {
			cleanup()
		}
	}()
	switch {
	case source.backup != nil:
		err = h.restoreBackupSnapshot(ctx, host, &target, source)
	case source.sourceType == "streaming":
		err = h.restoreStreaming(ctx, host, &target, source)
	default:
		err = errors.New("unsupported restore source")
	}
	if err != nil {
		return err
	}
	if source.storageSourcePath == "" {
		old := op.Layout().ForPointers(instance.ID, instance.CurrentVersionID, instance.CurrentGeneration, instance.CurrentStorageSnapshot)
		flags := "-a --no-preserve=ownership"
		if host.RuntimeProfile != nil {
			flags = "-a"
		}
		command := fmt.Sprintf("set -eu; test ! -e %s; mkdir -p %s; if test -d %s; then cp %s %s/. %s/; fi", shellescape.Quote(paths.StorageDir), shellescape.Quote(paths.StorageDir), shellescape.Quote(old.StorageDir), flags, shellescape.Quote(old.StorageDir), shellescape.Quote(paths.StorageDir))
		if err = op.RunCommand(ctx, command); err != nil {
			return err
		}
	}
	err = h.services.App.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := services.Instances.GetInstance(ctx, instance.ID)
		if err != nil {
			return err
		}
		if fresh.CurrentGeneration != instance.CurrentGeneration || fresh.CurrentStorageSnapshot != instance.CurrentStorageSnapshot || fresh.CurrentVersionID != instance.CurrentVersionID || fresh.GroupID != instance.GroupID || fresh.RetentionState == domain.RetentionStateDeleted {
			return errors.New("instance changed while restore was prepared")
		}
		nextNo, err := nextGenerationNo(ctx, tx, instance.ID)
		if err != nil {
			return err
		}
		snapshotNo, err := nextStorageSnapshotNo(ctx, tx, instance.ID)
		if err != nil {
			return err
		}
		cfg := config.LoadBackupRuntime()
		col, err := tx.FindCollectionByNameOrId("db_generations")
		if err != nil {
			return err
		}
		generation := pbcore.NewRecord(col)
		generation.Id = target.CurrentGeneration
		for key, value := range map[string]any{"instance": instance.ID, "generation_no": nextNo, "status": "active", "source": "restore", "base_backup": backupIDFromRestoreSource(source), "source_generation": source.sourceGeneration, "storage_snapshot": target.CurrentStorageSnapshot, "storage_provider": storageProviderOrDefault(cfg.Storage.Provider), "bucket": cfg.Storage.Bucket, "object_prefix": buildInstanceObjectPrefix(cfg.Storage.ObjectPrefix, instance.ID, target.CurrentGeneration), "restore_timestamp": source.restoreTimestamp, "notes": restoreNotes(source)} {
			generation.Set(key, value)
		}
		if err = tx.Save(generation); err != nil {
			return err
		}
		col, err = tx.FindCollectionByNameOrId("storage_snapshots")
		if err != nil {
			return err
		}
		snapshot := pbcore.NewRecord(col)
		snapshot.Id = target.CurrentStorageSnapshot
		previousSnapshot := source.sourceSnapshotID
		if source.storageSourcePath == "" {
			previousSnapshot = instance.CurrentStorageSnapshot
		}
		for key, value := range map[string]any{"instance": instance.ID, "snapshot_no": snapshotNo, "status": "active", "source": "restore", "backup": backupIDFromRestoreSource(source), "source_snapshot": previousSnapshot, "storage_provider": "local", "bucket": "local", "object_prefix": op.Layout().SnapshotDir(instance.ID, target.CurrentStorageSnapshot), "notes": restoreNotes(source), "meta": map[string]any{"restore_timestamp": source.restoreTimestamp, "source_storage_path": source.storageSourcePath}} {
			snapshot.Set(key, value)
		}
		if err = tx.Save(snapshot); err != nil {
			return err
		}
		for collection, id := range map[string]string{"db_generations": instance.CurrentGeneration, "storage_snapshots": instance.CurrentStorageSnapshot} {
			if id == "" {
				continue
			}
			row, findErr := tx.FindRecordById(collection, id)
			if errors.Is(findErr, sql.ErrNoRows) {
				continue
			}
			if findErr != nil {
				return findErr
			}
			if row.GetString("instance") != instance.ID {
				return errors.New("previous restore resource belongs to another instance")
			}
			row.Set("status", "superseded")
			if err = tx.Save(row); err != nil {
				return err
			}
		}
		versionNo := 0
		if fresh.CurrentVersionID != "" {
			version, err := tx.FindRecordById("instance_versions", fresh.CurrentVersionID)
			if err != nil {
				return err
			}
			if version.GetString("instance") != fresh.ID {
				return errors.New("current release belongs to another instance")
			}
			versionNo = version.GetInt("version_no")
			if !version.GetBool("recovery_ready") {
				version.Set("paired_generation", target.CurrentGeneration)
				version.Set("paired_storage_snapshot", target.CurrentStorageSnapshot)
				if err = tx.Save(version); err != nil {
					return err
				}
			}
		}
		fresh.CurrentGeneration = target.CurrentGeneration
		fresh.CurrentStorageSnapshot = target.CurrentStorageSnapshot
		fresh.ContainerID = instanceruntime.ContainerName(fresh.ID, versionNo, nextNo, snapshotNo)
		fresh.Status = domain.InstanceStatusStopped
		fresh.RetentionState = domain.RetentionStateStopped
		fresh.StoppedAt = nowUTC()
		fresh.LastErrorMessage = ""
		if err = services.Instances.SaveInstance(ctx, fresh); err != nil {
			return err
		}
		task.Payload["restore_committed"] = true
		if err = services.Tasks.SaveTask(ctx, task); err != nil {
			delete(task.Payload, "restore_committed")
			return err
		}
		*instance = *fresh
		return nil
	})
	if err != nil {
		delete(task.Payload, "restore_committed")
		return err
	}
	committed = true
	return syncRestoredAgent(ctx, host, instance)
}

func syncRestoredAgent(ctx context.Context, host *domain.Host, instance *domain.Instance) error {
	err := agentexec.SyncInstanceConfig(ctx, host, instance, config.LoadBackupRuntime())
	if errors.Is(err, agentexec.ErrAgentRuntimeDisabled) || errors.Is(err, agentexec.ErrAgentHostUnmanageable) {
		return nil
	}
	return err
}
