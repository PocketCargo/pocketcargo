package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/objectstorage"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type RestoreInstanceHandler struct {
	services service.Services
}

type restoreSource struct {
	sourceType        string
	sourceInstanceID  string
	backup            *domain.Backup
	sourceGeneration  string
	restoreTimestamp  string
	storageSourcePath string
	sourceSnapshotID  string
	sourceRef         string
}

func NewRestoreInstanceHandler(services service.Services) Handler {
	return RestoreInstanceHandler{services: services}
}

func (h RestoreInstanceHandler) Type() domain.TaskType {
	return domain.TaskTypeRestoreInstanceDB
}

func (h RestoreInstanceHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.InstanceID == "" || h.services.Instances == nil {
		return nil
	}
	err := h.restoreStaged(ctx, task)
	if err != nil && ctx.Err() == nil {
		if instance, _, loadErr := loadInstanceAndHost(ctx, h.services, task.InstanceID); loadErr == nil && instance != nil {
			saveInstanceRuntimeError(ctx, h.services, instance, err)
		}
	}
	return err
}

func (h RestoreInstanceHandler) validateRestoreSource(
	ctx context.Context,
	sourceType string,
	payload map[string]any,
) (*restoreSource, error) {
	out := &restoreSource{
		sourceType:       sourceType,
		sourceInstanceID: strings.TrimSpace(stringFromPayload(payload, "source_instance_id")),
		restoreTimestamp: strings.TrimSpace(stringFromPayload(payload, "restore_timestamp")),
	}

	switch sourceType {
	case string(domain.BackupTypeDailyFull), string(domain.BackupTypeManual), string(domain.BackupTypeFinalOnStop):
		if h.services.Backups == nil {
			return nil, errors.New("backup service is not configured")
		}
		backupID := strings.TrimSpace(stringFromPayload(payload, "backup_id"))
		if backupID == "" {
			return nil, fmt.Errorf("backup_id is required for %s restore", sourceType)
		}
		backup, err := h.services.Backups.GetBackup(ctx, backupID)
		if err != nil {
			return nil, err
		}
		if backup == nil {
			return nil, errors.New("backup not found")
		}
		if !backup.Type.IsRestorableBackup() {
			return nil, fmt.Errorf("backup type cannot be restored: %s", backup.Type)
		}
		// Older task payloads default source_type to daily_full. Accept that
		// default when the record is another full-snapshot backup.
		if sourceType == string(domain.BackupTypeDailyFull) && string(backup.Type) != sourceType {
			out.sourceType = string(backup.Type)
		} else if string(backup.Type) != sourceType {
			return nil, errors.New("backup type does not match the restore request")
		}
		if backup.Status != domain.BackupStatusCompleted {
			return nil, errors.New("backup must be completed")
		}
		if strings.TrimSpace(backup.StoragePath) == "" {
			return nil, errors.New("backup storage_path is required")
		}
		out.backup = backup
		out.sourceGeneration = strings.TrimSpace(backup.DBGeneration)
		out.storageSourcePath = storageArchivePathFromBackup(backup)
		out.sourceSnapshotID = strings.TrimSpace(backup.StorageSnapshotID)
		out.sourceRef = backup.ID
		if out.sourceType == string(domain.BackupTypeFinalOnStop) {
			if out.sourceSnapshotID == "" {
				return nil, errors.New("final_on_stop backup is missing its storage snapshot")
			}
			if out.storageSourcePath == "" {
				return nil, errors.New("final_on_stop backup is missing its storage archive")
			}
		}
		return out, nil
	case "streaming":
		sourceGenerationID := strings.TrimSpace(stringFromPayload(payload, "source_generation_id"))
		if sourceGenerationID == "" {
			return nil, errors.New("source_generation_id is required for streaming restore")
		}
		out.sourceGeneration = sourceGenerationID
		out.sourceRef = sourceGenerationID
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported restore source type: %s", sourceType)
	}
}

func (h RestoreInstanceHandler) restoreBackupSnapshot(
	ctx context.Context,
	host *domain.Host,
	instance *domain.Instance,
	source *restoreSource,
) error {
	runtimeCfg := config.LoadBackupRuntime()
	backupBytes, err := objectstorage.ReadBytes(ctx, runtimeCfg.Storage, source.backup.StoragePath)
	if err != nil {
		return fmt.Errorf("download %s backup: %w", source.backup.Type, err)
	}
	if err := agentexec.RestoreDatabaseBackup(ctx, host, instance, backupBytes); err != nil {
		return fmt.Errorf("restore database backup: %w", err)
	}

	if strings.TrimSpace(source.storageSourcePath) != "" {
		storageBytes, err := objectstorage.ReadBytes(ctx, runtimeCfg.Storage, source.storageSourcePath)
		if err != nil {
			return fmt.Errorf("download storage archive: %w", err)
		}
		if err := agentexec.RestoreStorageArchive(ctx, host, instance, storageBytes); err != nil {
			return fmt.Errorf("restore storage archive: %w", err)
		}
	}
	return nil
}

func (h RestoreInstanceHandler) restoreStreaming(ctx context.Context, host *domain.Host, instance *domain.Instance, source *restoreSource) error {
	cfg := config.LoadBackupRuntime()
	generation, err := h.services.App.FindRecordById("db_generations", source.sourceGeneration)
	if err != nil {
		return fmt.Errorf("source generation not found: %w", err)
	}
	sourceInstanceID := generation.GetString("instance")
	expected := source.sourceInstanceID
	if expected == "" {
		expected = instance.ID
	}
	if sourceInstanceID != expected {
		return errors.New("source generation does not belong to the selected instance")
	}
	sourceInstance, err := h.services.Instances.GetInstance(ctx, sourceInstanceID)
	if err != nil {
		return err
	}
	sourceGroup, err := h.services.Groups.GetGroup(ctx, sourceInstance.GroupID)
	if err != nil {
		return err
	}
	targetGroup, err := h.services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		return err
	}
	if sourceGroup.UserID == "" || sourceGroup.UserID != targetGroup.UserID {
		return errors.New("source generation belongs to another owner")
	}
	prefix := generation.GetString("object_prefix")
	if prefix == "" {
		prefix = buildInstanceObjectPrefix(cfg.Storage.ObjectPrefix, sourceInstanceID, source.sourceGeneration)
	}
	if bucket := generation.GetString("bucket"); bucket != "" {
		cfg.Storage.Bucket = bucket
	}
	replicaURL := agentexec.BuildReplicaURL(cfg.Storage, prefix)
	return agentexec.RestoreStreamingDatabase(ctx, host, instance, replicaURL, source.restoreTimestamp, cfg.Storage)
}

func nextGenerationNo(ctx context.Context, app pbcore.App, instanceID string) (int, error) {
	if app == nil {
		return 1, nil
	}
	records := []*pbcore.Record{}
	query := app.RecordQuery("db_generations").
		AndWhere(dbx.HashExp{"db_generations.instance": instanceID}).
		OrderBy("db_generations.generation_no DESC").
		OrderBy("db_generations.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&records); err != nil {
		return 0, err
	}
	if len(records) == 0 || records[0] == nil {
		return 1, nil
	}
	return records[0].GetInt("generation_no") + 1, nil
}

func storageArchivePathFromBackup(backup *domain.Backup) string {
	if backup == nil {
		return ""
	}
	if value := strings.TrimSpace(metaStringFromMap(backup.Meta, "storage_s3_path")); value != "" {
		return value
	}
	if value := strings.TrimSpace(metaStringFromMap(backup.Meta, "storage_path")); value != "" {
		return value
	}
	return ""
}

func storageObjectPrefixFromRestoreSource(source *restoreSource) string {
	if source == nil || source.backup == nil {
		return ""
	}
	if value := strings.TrimSpace(metaStringFromMap(source.backup.Meta, "storage_object_prefix")); value != "" {
		return value
	}
	return strings.TrimSpace(metaStringFromMap(source.backup.Meta, "object_prefix"))
}

func backupIDFromRestoreSource(source *restoreSource) string {
	if source == nil || source.backup == nil {
		return ""
	}
	return strings.TrimSpace(source.backup.ID)
}

func restoreNotes(source *restoreSource) string {
	switch {
	case source == nil:
		return "restored"
	case source.backup != nil:
		return fmt.Sprintf("restored from %s backup %s", source.backup.Type, strings.TrimSpace(source.backup.ID))
	case source.sourceType == "streaming" && strings.TrimSpace(source.sourceGeneration) != "":
		return "restored from streaming generation " + strings.TrimSpace(source.sourceGeneration)
	default:
		return "restored"
	}
}

func metaStringFromMap(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	value, ok := meta[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
