package handlers

import (
	"context"
	"errors"
	"fmt"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
	"os"
	"sort"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/objectstorage"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type BackupTaskHandler struct {
	services   service.Services
	taskType   domain.TaskType
	backupType domain.BackupType
}

func NewBackupManualHandler(services service.Services) Handler {
	return BackupTaskHandler{
		services:   services,
		taskType:   domain.TaskTypeBackupManual,
		backupType: domain.BackupTypeManual,
	}
}

func NewFinalBackupHandler(services service.Services) Handler {
	return BackupTaskHandler{
		services:   services,
		taskType:   domain.TaskTypeFinalBackup,
		backupType: domain.BackupTypeFinalOnStop,
	}
}

func NewDailyFullBackupHandler(services service.Services) Handler {
	return BackupTaskHandler{
		services:   services,
		taskType:   domain.TaskTypeDailyFullBackup,
		backupType: domain.BackupTypeDailyFull,
	}
}

func (h BackupTaskHandler) Type() domain.TaskType {
	return h.taskType
}

func (h BackupTaskHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.InstanceID == "" {
		return nil
	}
	if h.services.Instances == nil {
		return nil
	}

	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil {
		return nil
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		return fmt.Errorf("instance is deleted")
	}

	runtimeInstance := *instance
	if instance.Status == domain.InstanceStatusMigrating {
		previous := domain.InstanceStatus(stringFromPayload(task.Payload, "prev_status"))
		if previous != domain.InstanceStatusRunning && previous != domain.InstanceStatusStopped {
			previous = domain.InstanceStatusStopped
		}
		runtimeInstance.Status = previous
	}
	_, err = runAndRecordBackup(ctx, h.services, host, &runtimeInstance, h.backupType, task.ID)
	if err != nil {
		return errors.Join(err, h.saveOutcome(ctx, instance, err))
	}
	if h.backupType == domain.BackupTypeDailyFull {
		retainCount := dailyFullRetentionCount(task)
		if retainCount > 0 {
			if err := h.pruneDailyFullBackups(ctx, host, instance.ID, retainCount); err != nil {
				return errors.Join(err, h.saveOutcome(ctx, instance, err))
			}
		}
	}

	return h.saveOutcome(ctx, instance, nil)
}

func (h BackupTaskHandler) pruneDailyFullBackups(
	ctx context.Context,
	host *domain.Host,
	instanceID string,
	retainCount int,
) error {
	if h.services.Backups == nil || instanceID == "" || retainCount <= 0 {
		return nil
	}

	backups, err := h.services.Backups.ListBackupsByInstance(ctx, instanceID, 2000)
	if err != nil {
		return err
	}

	dailyCompleted := make([]*domain.Backup, 0, len(backups))
	for _, backup := range backups {
		if backup == nil {
			continue
		}
		if backup.Type != domain.BackupTypeDailyFull || backup.Status != domain.BackupStatusCompleted {
			continue
		}
		dailyCompleted = append(dailyCompleted, backup)
	}

	sort.Slice(dailyCompleted, func(i, j int) bool {
		return dailyCompleted[i].CreatedAt.After(dailyCompleted[j].CreatedAt)
	})
	if len(dailyCompleted) <= retainCount {
		return nil
	}

	for _, stale := range dailyCompleted[retainCount:] {
		if stale == nil {
			continue
		}
		if err := cleanupBackup(ctx, host, stale); err != nil {
			return err
		}
		if err := h.services.Backups.DeleteBackup(ctx, stale.ID); err != nil {
			return err
		}
	}

	return nil
}

func cleanupBackupArtifact(ctx context.Context, host *domain.Host, storagePath string) error {
	path := strings.TrimSpace(storagePath)
	if path == "" {
		return nil
	}
	if strings.HasPrefix(path, "s3://") {
		return objectstorage.DeleteByS3Path(ctx, config.LoadBackupRuntime().Storage, path)
	}
	if host != nil && host.AccessMode == domain.AccessModeSSH && !isBackupDryRunEnabled() {
		if isDestroyedProviderHost(host) {
			return nil
		}
		if !strings.HasPrefix(path, "/var/lib/pocketcargo/backups/") {
			return fmt.Errorf("remote legacy backup requires explicit cleanup outside its managed backup root")
		}
		op, err := hostfs.ForHost(host)
		if err != nil {
			return err
		}
		return op.RunHostCommand(ctx, "rm -f -- "+shellescape.Quote(path))
	}
	// Local-mode backup staging files belong to the controller account.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
func cleanupBackup(ctx context.Context, host *domain.Host, backup *domain.Backup) error {
	if backup == nil {
		return nil
	}
	runtimeCfg := config.LoadBackupRuntime()
	if prefix := backupS3PrefixFromRecord(backup, runtimeCfg.Storage); prefix != "" {
		if err := objectstorage.DeleteByS3Prefix(ctx, runtimeCfg.Storage, prefix); err != nil {
			return err
		}
	}
	if err := cleanupBackupArtifact(ctx, host, backup.StoragePath); err != nil {
		return err
	}
	for _, key := range []string{"storage_s3_path", "storage_path"} {
		if value, _ := backup.Meta[key].(string); value != "" && value != backup.StoragePath {
			if err := cleanupBackupArtifact(ctx, host, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// backupS3PrefixFromRecord locates every upload attempt for a requested
// backup, including attempts whose completion report never reached the
// controller. Old records fall back to their recorded object path.
func backupS3PrefixFromRecord(backup *domain.Backup, storage config.BackupStorageConfig) string {
	if backup == nil {
		return ""
	}
	backupID := strings.TrimSpace(backup.ID)
	expectedSuffix := "/" + backupID + "/"
	validPrefix := func(value string) bool {
		return backupID != "" && strings.HasPrefix(value, "s3://") && strings.Contains(value, "/backups/") && strings.HasSuffix(value, expectedSuffix)
	}
	if value := strings.TrimSpace(metaStringFromMap(backup.Meta, "backup_s3_prefix")); value != "" {
		if validPrefix(value) {
			return value
		}
	}
	path := strings.TrimSpace(backup.StoragePath)
	if strings.HasPrefix(path, "s3://") {
		if index := strings.LastIndex(path, "/"); index > len("s3://") {
			prefix := path[:index] + "/"
			if validPrefix(prefix) {
				return prefix
			}
		}
	}
	if strings.TrimSpace(backup.TaskID) == "" || backupID == "" || strings.TrimSpace(storage.Bucket) == "" {
		return ""
	}
	key := backupObjectPrefixKey(storage.ObjectPrefix, backup.InstanceID, backup.DBGeneration, backup.Type, backupID)
	if key == "" {
		return ""
	}
	return "s3://" + strings.TrimSpace(storage.Bucket) + "/" + key
}

func dailyFullRetentionCount(task *domain.Task) int {
	if task != nil && task.Payload != nil {
		if count := intFromAny(task.Payload["daily_full_retention_count"]); count > 0 {
			return count
		}
		if count := intFromAny(task.Payload["retention_count"]); count > 0 {
			return count
		}
	}
	return envPositiveInt("POCKETCARGO_DAILY_FULL_RETENTION_COUNT")
}

func intFromAny(raw any) int {
	switch value := raw.(type) {
	case int:
		return value
	case int8:
		return int(value)
	case int16:
		return int(value)
	case int32:
		return int(value)
	case int64:
		return int(value)
	case float32:
		return int(value)
	case float64:
		return int(value)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

func envPositiveInt(key string) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return 0
	}
	return parsed
}

// A backup owns its result message, never the release pointers or runtime state.
func (h BackupTaskHandler) saveOutcome(ctx context.Context, observed *domain.Instance, result error) error {
	return h.services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := scoped.Instances.GetInstance(ctx, observed.ID)
		if err != nil {
			return err
		}
		if fresh.GroupID != observed.GroupID || fresh.CurrentVersionID != observed.CurrentVersionID || fresh.CurrentGeneration != observed.CurrentGeneration || fresh.CurrentStorageSnapshot != observed.CurrentStorageSnapshot || fresh.Status != observed.Status || fresh.RetentionState != observed.RetentionState || fresh.LastErrorMessage != observed.LastErrorMessage {
			return nil
		}
		fresh.LastErrorMessage = ""
		if result != nil {
			fresh.LastErrorMessage = result.Error()
		}
		return scoped.Instances.SaveInstance(ctx, fresh)
	})
}
