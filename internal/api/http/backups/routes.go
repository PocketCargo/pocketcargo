package backupsapi

import (
	"context"
	"database/sql"
	"errors"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

const backupsCollectionPath = "/api/instance-backups"

var (
	errBackupInstanceChanged = errors.New("instance changed; refresh before retrying")
	errBackupInstanceBusy    = errors.New("wait for the current instance task to finish")
)

type resolver func() (service.Services, error)

type createBackupRequest struct {
	InstanceID string `json:"instance_id"`
}

type backupResponse struct {
	ID                string         `json:"id"`
	InstanceID        string         `json:"instance_id"`
	TaskID            string         `json:"task_id"`
	Type              string         `json:"type"`
	Status            string         `json:"status"`
	DBGeneration      string         `json:"db_generation,omitempty"`
	StorageSnapshotID string         `json:"storage_snapshot_id,omitempty"`
	StoragePath       string         `json:"storage_path"`
	FileSize          int64          `json:"file_size"`
	ErrorMessage      string         `json:"error_message"`
	Meta              map[string]any `json:"meta,omitempty"`
	CreatedAt         string         `json:"created_at"`
	UpdatedAt         string         `json:"updated_at"`
}

type listBackupsResponse struct {
	Items []backupResponse `json:"items"`
}

type queueBackupResponse struct {
	OK         bool   `json:"ok"`
	InstanceID string `json:"instance_id"`
	TaskID     string `json:"task_id"`
	State      string `json:"state"`
}

func Register(builder *appkit.Builder, resolve resolver) {
	builder.HandleRouteFunc("", backupsCollectionPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleListBackups(r.Context(), w, r, resolve)
		case http.MethodPost:
			handleCreateBackup(r.Context(), w, r, resolve)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})
}

func handleListBackups(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	instanceID := strings.TrimSpace(r.URL.Query().Get("instance_id"))
	if instanceID == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "instance_id is required"})
		return
	}
	rawType := strings.TrimSpace(r.URL.Query().Get("type"))
	rawStatus := strings.TrimSpace(r.URL.Query().Get("status"))
	if _, _, _, status, err := loadOwnedInstance(ctx, services, userID, instanceID); err != nil {
		common.WriteJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	typeFilter := domain.BackupType("")
	if rawType != "" {
		normalized, err := normalizeBackupTypeFilter(rawType)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		typeFilter = normalized
	}

	statusFilter := domain.BackupStatus("")
	if rawStatus != "" {
		normalized, err := normalizeBackupStatusFilter(rawStatus)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		statusFilter = normalized
	}

	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		if parsed > 500 {
			parsed = 500
		}
		limit = parsed
	}

	fetchLimit := limit
	if typeFilter != "" || statusFilter != "" {
		fetchLimit = 500
	}
	rows, err := services.Backups.ListBackupsByInstance(ctx, instanceID, fetchLimit)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]backupResponse, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		if typeFilter != "" && row.Type != typeFilter {
			continue
		}
		if statusFilter != "" && row.Status != statusFilter {
			continue
		}
		items = append(items, mapBackup(row))
		if len(items) >= limit {
			break
		}
	}
	common.WriteJSON(w, http.StatusOK, listBackupsResponse{Items: items})
}

func handleCreateBackup(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	req := createBackupRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	instanceID := strings.TrimSpace(req.InstanceID)
	if instanceID == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "instance_id is required"})
		return
	}

	instance, group, host, status, err := loadOwnedInstance(ctx, services, userID, instanceID)
	if err != nil {
		common.WriteJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is deleted"})
		return
	}
	if instance.Status == domain.InstanceStatusMigrating {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "instance is busy"})
		return
	}

	task := &domain.Task{
		Type:       domain.TaskTypeBackupManual,
		Status:     domain.TaskStatusPending,
		InstanceID: instance.ID,
		GroupID:    group.ID,
		HostID:     host.ID,
		MaxRetries: 3,
		Payload: map[string]any{
			"reason":      "user_manual_backup",
			"instance_id": instance.ID,
			"group_id":    group.ID,
			"host_id":     host.ID,
		},
		IdempotencyKey: "backup_manual:" + instance.ID + ":" + strconv.FormatInt(time.Now().UnixNano(), 10),
	}
	if err := services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := scoped.Instances.GetInstance(ctx, instance.ID)
		if err != nil {
			return err
		}
		if fresh.GroupID != instance.GroupID || fresh.Status != instance.Status || fresh.RetentionState == domain.RetentionStateDeleted || fresh.Status == domain.InstanceStatusDeleted || fresh.Status == domain.InstanceStatusMigrating {
			return errBackupInstanceChanged
		}
		busy, err := service.InstanceOperationBusy(tx, fresh.ID)
		if err != nil {
			return err
		}
		if busy {
			return errBackupInstanceBusy
		}
		return scoped.Tasks.SaveTask(ctx, task)
	}); err != nil {
		if errors.Is(err, errBackupInstanceChanged) || errors.Is(err, errBackupInstanceBusy) {
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, queueBackupResponse{
		OK:         true,
		InstanceID: instance.ID,
		TaskID:     task.ID,
		State:      "backup_queued",
	})
}

func loadOwnedInstance(
	ctx context.Context,
	services service.Services,
	userID string,
	instanceID string,
) (*domain.Instance, *domain.Group, *domain.Host, int, error) {
	instance, err := services.Instances.GetInstance(ctx, instanceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, http.StatusNotFound, errors.New("instance not found")
		}
		return nil, nil, nil, http.StatusInternalServerError, err
	}

	group, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, http.StatusNotFound, errors.New("group not found")
		}
		return nil, nil, nil, http.StatusInternalServerError, err
	}
	if group.UserID != userID {
		return nil, nil, nil, http.StatusForbidden, errors.New("forbidden")
	}

	host, err := services.Hosts.GetHost(ctx, group.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, http.StatusNotFound, errors.New("host not found")
		}
		return nil, nil, nil, http.StatusInternalServerError, err
	}
	if host.UserID != userID {
		return nil, nil, nil, http.StatusForbidden, errors.New("forbidden")
	}

	return instance, group, host, 0, nil
}

func mapBackup(backup *domain.Backup) backupResponse {
	return backupResponse{
		ID:                backup.ID,
		InstanceID:        backup.InstanceID,
		TaskID:            backup.TaskID,
		Type:              string(backup.Type),
		Status:            string(backup.Status),
		DBGeneration:      backup.DBGeneration,
		StorageSnapshotID: backup.StorageSnapshotID,
		StoragePath:       backup.StoragePath,
		FileSize:          backup.FileSize,
		ErrorMessage:      backup.ErrorMessage,
		Meta:              backup.Meta,
		CreatedAt:         backup.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:         backup.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func normalizeBackupTypeFilter(raw string) (domain.BackupType, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(domain.BackupTypeManual):
		return domain.BackupTypeManual, nil
	case string(domain.BackupTypeFinalOnStop):
		return domain.BackupTypeFinalOnStop, nil
	case string(domain.BackupTypeDailyFull), "daily_full_snapshot", "litestream_snapshot":
		return domain.BackupTypeDailyFull, nil
	default:
		return "", errors.New("invalid backup type")
	}
}

func normalizeBackupStatusFilter(raw string) (domain.BackupStatus, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(domain.BackupStatusPending):
		return domain.BackupStatusPending, nil
	case string(domain.BackupStatusCompleted):
		return domain.BackupStatusCompleted, nil
	case string(domain.BackupStatusFailed):
		return domain.BackupStatusFailed, nil
	default:
		return "", errors.New("invalid backup status")
	}
}
