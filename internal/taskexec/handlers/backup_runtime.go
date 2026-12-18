package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	agentcfg "github.com/pocketcargo/pocketcargo/internal/agent/config"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/objectstorage"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

func runAndRecordBackup(
	ctx context.Context,
	services service.Services,
	host *domain.Host,
	instance *domain.Instance,
	backupType domain.BackupType,
	taskID string,
) (*domain.Backup, error) {
	if instance == nil {
		return nil, errors.New("instance is required")
	}
	if services.Backups == nil {
		return nil, errors.New("backup service is not configured")
	}
	backupUserID, err := resolveBackupUserID(ctx, services, instance)
	if err != nil {
		return nil, err
	}

	if isBackupDryRunEnabled() {
		return runDryRunBackup(ctx, services, instance, backupUserID, backupType, taskID)
	}
	if host == nil {
		return nil, errors.New("host is required")
	}

	backup, err := findOrCreateBackup(ctx, services, instance, backupUserID, backupType, taskID)
	if err != nil {
		return nil, err
	}
	if backup.InstanceID != instance.ID || backup.Type != backupType || backup.DBGeneration != strings.TrimSpace(instance.CurrentGeneration) {
		return nil, errors.New("backup identity no longer matches this operation")
	}
	runtimeCfg := config.LoadBackupRuntime()
	if err := ensureRequestedBackupPrefix(ctx, services, instance, backup, runtimeCfg); err != nil {
		return nil, err
	}
	if backup.Status == domain.BackupStatusCompleted && (backupType != domain.BackupTypeFinalOnStop || backup.StorageSnapshotID != "") {
		return backup, nil
	}
	if err := agentexec.SyncInstanceConfig(ctx, host, instance, runtimeCfg); err != nil {
		return nil, failRequestedBackup(ctx, services, backup.ID, err)
	}
	if backup.Status != domain.BackupStatusCompleted {
		request := agentcfg.BackupRequest{BackupID: backup.ID, TaskID: taskID, Type: string(backupType)}
		if runErr := agentexec.RunDailyFullOnce(ctx, host, instance.ID, request); runErr != nil {
			fresh, loadErr := services.Backups.GetBackup(ctx, backup.ID)
			if loadErr != nil {
				return nil, errors.Join(runErr, loadErr)
			}
			if fresh.Status != domain.BackupStatusCompleted {
				return nil, failRequestedBackup(ctx, services, backup.ID, runErr)
			}
		}
		backup, err = waitForRequestedBackup(ctx, services, backup.ID, instance.ID, taskID, backupType)
		if err != nil {
			return nil, failRequestedBackup(ctx, services, backup.ID, err)
		}
	}

	if backupType == domain.BackupTypeFinalOnStop && backup.StorageSnapshotID == "" {
		if err := finalizeStorageArchive(ctx, services, host, instance, backup, runtimeCfg); err != nil {
			return backup, err
		}
	}
	return backup, nil
}

func runDryRunBackup(
	ctx context.Context,
	services service.Services,
	instance *domain.Instance,
	backupUserID string,
	backupType domain.BackupType,
	taskID string,
) (*domain.Backup, error) {
	backup, err := findOrCreateBackup(ctx, services, instance, backupUserID, backupType, taskID)
	if err != nil {
		return nil, err
	}
	if backup.Status == domain.BackupStatusCompleted {
		return backup, nil
	}
	result, err := createDryRunBackupArtifact(instance.ID)
	if err != nil {
		backup.Status = domain.BackupStatusFailed
		backup.ErrorMessage = err.Error()
		if saveErr := services.Backups.SaveBackup(ctx, backup); saveErr != nil {
			return backup, errors.Join(err, saveErr)
		}
		return backup, err
	}

	backup.Status = domain.BackupStatusCompleted
	backup.StoragePath = result.StoragePath
	backup.FileSize = result.FileSize
	backup.DBGeneration = strings.TrimSpace(instance.CurrentGeneration)
	backup.ErrorMessage = ""
	backup.Meta = map[string]any{"dry_run": true}
	if err := services.Backups.SaveBackup(ctx, backup); err != nil {
		return backup, err
	}
	return backup, nil
}

func findOrCreateBackup(
	ctx context.Context,
	services service.Services,
	instance *domain.Instance,
	backupUserID string,
	backupType domain.BackupType,
	taskID string,
) (*domain.Backup, error) {
	if instance == nil {
		return nil, errors.New("instance is required")
	}
	if taskID != "" {
		existing, err := services.Backups.GetBackupByTaskID(ctx, taskID)
		if err == nil && existing != nil {
			return existing, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	backup := &domain.Backup{
		UserID:       backupUserID,
		InstanceID:   instance.ID,
		TaskID:       taskID,
		Type:         backupType,
		Status:       domain.BackupStatusPending,
		DBGeneration: strings.TrimSpace(instance.CurrentGeneration),
	}
	if err := services.Backups.SaveBackup(ctx, backup); err != nil {
		return nil, err
	}
	return backup, nil
}

func waitForRequestedBackup(ctx context.Context, services service.Services, backupID, instanceID, taskID string, kind domain.BackupType) (*domain.Backup, error) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		backup, err := services.Backups.GetBackup(ctx, backupID)
		if err != nil {
			return nil, err
		}
		if backup.InstanceID != instanceID || backup.TaskID != taskID || backup.Type != kind {
			return nil, errors.New("backup report identity mismatch")
		}
		switch backup.Status {
		case domain.BackupStatusCompleted:
			return backup, nil
		case domain.BackupStatusFailed:
			return nil, fmt.Errorf("backup failed: %s", backup.ErrorMessage)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, errors.New("requested backup report did not appear")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func finalizeStorageArchive(
	ctx context.Context,
	services service.Services,
	host *domain.Host,
	instance *domain.Instance,
	backup *domain.Backup,
	runtimeCfg config.BackupRuntimeConfig,
) error {
	if backup == nil || strings.TrimSpace(backup.ID) == "" {
		return errors.New("backup id is required")
	}
	archiveBytes, watermarkTS, err := agentexec.ArchiveStorage(ctx, host, instance)
	if err != nil {
		return fmt.Errorf("archive storage: %w", err)
	}
	storage := runtimeCfg.Storage
	objectPrefix := buildInstanceObjectPrefix(storage.ObjectPrefix, instance.ID, instance.CurrentGeneration)
	generationID := strings.TrimSpace(backup.DBGeneration)
	if generationID == "" {
		generationID = strings.TrimSpace(instance.CurrentGeneration)
	}
	backupPrefix := backupObjectPrefixKey(storage.ObjectPrefix, instance.ID, generationID, backup.Type, backup.ID)
	objectKey := strings.Trim(backupPrefix+"storage/"+time.Now().UTC().Format("20060102T150405Z")+".tgz", "/")
	upload, err := objectstorage.UploadBytes(ctx, storage, objectKey, archiveBytes, "application/gzip")
	if err != nil {
		return fmt.Errorf("upload storage archive: %w", err)
	}

	meta := cloneMapForBackup(backup.Meta)
	meta["storage_s3_path"] = upload.S3Path
	meta["storage_bucket"] = strings.TrimSpace(storage.Bucket)
	meta["storage_object_key"] = upload.ObjectKey
	meta["storage_object_prefix"] = objectPrefix
	meta["storage_file_size"] = upload.FileSize
	meta["storage_sha256"] = upload.SHA256
	meta["storage_provider"] = storageProviderOrDefault(storage.Provider)
	meta["storage_endpoint"] = strings.TrimSpace(storage.Endpoint)
	meta["storage_region"] = strings.TrimSpace(storage.Region)
	meta["storage_force_path_style"] = storage.ForcePathStyle
	meta["storage_watermark_ts"] = watermarkTS
	meta["storage_linked_backup_id"] = backup.ID
	backup.Meta = meta
	if err := services.Backups.SaveBackup(ctx, backup); err != nil {
		return fmt.Errorf("save backup meta: %w", err)
	}

	snapshotID, err := createStorageSnapshot(ctx, services.App, instance.ID, storage, objectPrefix, watermarkTS, backup.ID)
	if err != nil {
		return fmt.Errorf("create storage snapshot: %w", err)
	}
	backup.StorageSnapshotID = snapshotID
	if err := services.Backups.SaveBackup(ctx, backup); err != nil {
		return fmt.Errorf("save backup storage snapshot: %w", err)
	}
	return nil
}

func createStorageSnapshot(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	storage config.BackupStorageConfig,
	objectPrefix string,
	watermarkTS string,
	backupID string,
) (string, error) {
	if app == nil {
		return "", errors.New("pocketbase app is not ready")
	}
	collection, err := app.FindCollectionByNameOrId("storage_snapshots")
	if err != nil {
		return "", err
	}
	nextNo, err := nextStorageSnapshotNo(ctx, app, instanceID)
	if err != nil {
		return "", err
	}

	record := pbcore.NewRecord(collection)
	record.Set("instance", instanceID)
	record.Set("snapshot_no", nextNo)
	record.Set("status", "active")
	record.Set("source", "backup")
	record.Set("storage_provider", storageProviderOrDefault(storage.Provider))
	record.Set("bucket", strings.TrimSpace(storage.Bucket))
	record.Set("object_prefix", objectPrefix)
	record.Set("backup", backupID)
	record.Set("notes", "storage snapshot created by final backup")
	record.Set("meta", map[string]any{"backup_id": backupID})
	if strings.TrimSpace(watermarkTS) != "" {
		record.Set("watermark_ts", strings.TrimSpace(watermarkTS))
	}
	if err := app.SaveWithContext(ctx, record); err != nil {
		return "", err
	}
	return record.Id, nil
}

func resolveBackupUserID(ctx context.Context, services service.Services, instance *domain.Instance) (string, error) {
	if instance == nil {
		return "", errors.New("instance is required")
	}
	if services.Groups == nil {
		return "", errors.New("group service is not configured")
	}
	group, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(group.UserID), nil
}

func nextStorageSnapshotNo(ctx context.Context, app pbcore.App, instanceID string) (int, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery("storage_snapshots").
		AndWhere(dbx.HashExp{"storage_snapshots.instance": instanceID}).
		OrderBy("storage_snapshots.snapshot_no DESC").
		OrderBy("storage_snapshots.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return 0, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return 1, nil
	}
	current := rows[0].GetInt("snapshot_no")
	if current < 1 {
		current = 1
	}
	return current + 1, nil
}

func cloneMapForBackup(input map[string]any) map[string]any {
	if len(input) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func buildInstanceObjectPrefix(basePrefix string, instanceID string, generationID string) string {
	parts := make([]string, 0, 4)
	if value := strings.Trim(strings.TrimSpace(basePrefix), "/"); value != "" {
		parts = append(parts, value)
	}
	parts = append(parts, "instances", strings.TrimSpace(instanceID))
	if value := strings.Trim(strings.TrimSpace(generationID), "/"); value != "" {
		parts = append(parts, value)
	}
	return strings.Join(parts, "/")
}

// backupObjectPrefixKey groups every upload attempt for a requested backup.
// The agent uses the same layout, which lets cleanup locate attempts that were
// uploaded before their completion report reached the controller.
func backupObjectPrefixKey(basePrefix, instanceID, generationID string, backupType domain.BackupType, backupID string) string {
	base := buildInstanceObjectPrefix(basePrefix, instanceID, generationID)
	key := strings.Trim(strings.Join([]string{base, "backups", string(backupType), strings.TrimSpace(backupID)}, "/"), "/")
	if key == "" {
		return ""
	}
	return key + "/"
}

func ensureRequestedBackupPrefix(
	ctx context.Context,
	services service.Services,
	instance *domain.Instance,
	backup *domain.Backup,
	runtimeCfg config.BackupRuntimeConfig,
) error {
	if backup == nil || instance == nil || services.Backups == nil {
		return nil
	}
	prefix := requestedBackupS3Prefix(runtimeCfg.Storage, instance, backup)
	if prefix == "" {
		return nil
	}
	if backup.Meta == nil {
		backup.Meta = map[string]any{}
	}
	if strings.TrimSpace(metaStringFromMap(backup.Meta, "backup_s3_prefix")) == prefix {
		return nil
	}
	backup.Meta["backup_s3_prefix"] = prefix
	return services.Backups.SaveBackup(ctx, backup)
}

func requestedBackupS3Prefix(storage config.BackupStorageConfig, instance *domain.Instance, backup *domain.Backup) string {
	if backup == nil || instance == nil || strings.TrimSpace(storage.Bucket) == "" || strings.TrimSpace(backup.ID) == "" {
		return ""
	}
	generationID := strings.TrimSpace(backup.DBGeneration)
	if generationID == "" {
		generationID = strings.TrimSpace(instance.CurrentGeneration)
	}
	key := backupObjectPrefixKey(storage.ObjectPrefix, instance.ID, generationID, backup.Type, backup.ID)
	if key == "" {
		return ""
	}
	return "s3://" + strings.TrimSpace(storage.Bucket) + "/" + key
}

func storageProviderOrDefault(value string) string {
	if strings.TrimSpace(value) == "" {
		return "s3"
	}
	return strings.TrimSpace(value)
}

func createDryRunBackupArtifact(instanceID string) (dryRunResult, error) {
	backupRoot := strings.TrimSpace(settings.Get(settings.KeyBackupRoot))
	if backupRoot == "" {
		backupRoot = "./pb_backups"
	}

	dir := filepath.Join(backupRoot, instanceID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return dryRunResult{}, fmt.Errorf("create backup dir: %w", err)
	}

	filename := time.Now().UTC().Format("20060102T150405Z") + ".dryrun.txt"
	target := filepath.Join(dir, filename)
	content := []byte("dry-run backup for instance " + instanceID + "\n")
	if err := os.WriteFile(target, content, 0o644); err != nil {
		return dryRunResult{}, fmt.Errorf("write dry-run backup file: %w", err)
	}

	return dryRunResult{
		StoragePath: target,
		FileSize:    int64(len(content)),
	}, nil
}

type dryRunResult struct {
	StoragePath string
	FileSize    int64
}

func isBackupDryRunEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("POCKETCARGO_BACKUP_DRY_RUN")))
	if raw == "" {
		return false
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		_, err := strconv.Atoi(raw)
		return err == nil
	}
}

func sortBackupsByCreated(backups []*domain.Backup) {
	sort.Slice(backups, func(i, j int) bool {
		if backups[i] == nil {
			return false
		}
		if backups[j] == nil {
			return true
		}
		return backups[i].CreatedAt.After(backups[j].CreatedAt)
	})
}

func failRequestedBackup(ctx context.Context, services service.Services, backupID string, cause error) error {
	err := services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		backup, err := scoped.Backups.GetBackup(ctx, backupID)
		if err != nil {
			return err
		}
		if backup.Status == domain.BackupStatusCompleted {
			return nil
		}
		backup.Status = domain.BackupStatusFailed
		backup.ErrorMessage = cause.Error()
		return scoped.Backups.SaveBackup(ctx, backup)
	})
	return errors.Join(cause, err)
}
