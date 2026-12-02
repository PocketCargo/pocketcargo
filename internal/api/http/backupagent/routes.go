package backupagentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

const (
	backupAgentHeartbeatPath = "/api/pocketcargo/backup-agent/heartbeat"
	backupAgentInstancesPath = "/api/pocketcargo/backup-agent/instances/"
	backupAgentHostsPath     = "/api/pocketcargo/backup-agent/hosts/"

	instanceVersionsCollection = "instance_versions"
	artifactsCollection        = "artifacts"
	versionArtifactsCollection = "version_artifacts"
)

type resolver func() (service.Services, error)
type appResolver func() pbcore.App

var errTargetVersionInvalid = errors.New("invalid target version")

type heartbeatRequest struct {
	Version string         `json:"version"`
	Meta    map[string]any `json:"meta"`
}

type runtimeSyncStatusRequest struct {
	Status            string         `json:"status"`
	LastRuntimeSyncAt string         `json:"last_runtime_sync_at,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
}

type hostDiskStatusRequest struct {
	Status         string         `json:"status"`
	CheckedAt      string         `json:"checked_at,omitempty"`
	UsedBytes      int64          `json:"used_bytes,omitempty"`
	TotalBytes     int64          `json:"total_bytes,omitempty"`
	AvailableBytes int64          `json:"available_bytes,omitempty"`
	Details        map[string]any `json:"details,omitempty"`
}

type instanceDiskStatusRequest struct {
	Status     string         `json:"status"`
	CheckedAt  string         `json:"checked_at,omitempty"`
	UsedBytes  int64          `json:"used_bytes,omitempty"`
	LimitBytes int64          `json:"limit_bytes,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
}

type backupReportRequest struct {
	BackupID             string         `json:"backup_id,omitempty"`
	TaskID               string         `json:"task_id,omitempty"`
	Type                 string         `json:"type"`
	Status               string         `json:"status"`
	DBGeneration         string         `json:"db_generation,omitempty"`
	StorageProvider      string         `json:"storage_provider,omitempty"`
	Bucket               string         `json:"bucket,omitempty"`
	ObjectPrefix         string         `json:"object_prefix,omitempty"`
	S3Path               string         `json:"s3_path"`
	FileSize             int64          `json:"file_size,omitempty"`
	LitestreamGeneration string         `json:"litestream_generation,omitempty"`
	RestoreTimestamp     string         `json:"restore_timestamp,omitempty"`
	Meta                 map[string]any `json:"meta,omitempty"`
}

type backupPatchRequest struct {
	MetaMerge map[string]any `json:"meta_merge,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

type backupItemResponse struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	S3Path       string `json:"s3_path"`
	Bucket       string `json:"bucket"`
	ObjectPrefix string `json:"object_prefix"`
	Created      string `json:"created"`
	RetainUntil  string `json:"retain_until"`
}

type backupListResponse struct {
	Items []backupItemResponse `json:"items"`
}

type migrationImportRequest struct {
	Path            string `json:"path"`
	Content         string `json:"content"`
	Size            int64  `json:"size"`
	SHA256          string `json:"sha256"`
	Source          string `json:"source,omitempty"`
	TargetVersionID string `json:"target_version_id,omitempty"`
}

type storageSnapshotCreateRequest struct {
	BackupID        string         `json:"backup_id,omitempty"`
	Status          string         `json:"status"`
	Source          string         `json:"source"`
	StorageProvider string         `json:"storage_provider"`
	Bucket          string         `json:"bucket"`
	ObjectPrefix    string         `json:"object_prefix"`
	WatermarkTS     string         `json:"watermark_ts,omitempty"`
	SourceSnapshot  string         `json:"source_snapshot,omitempty"`
	Notes           string         `json:"notes,omitempty"`
	Meta            map[string]any `json:"meta,omitempty"`
}

type migrationManifestResponse struct {
	Items []migrationManifestItem `json:"items"`
}

type migrationManifestItem struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func Register(builder *appkit.Builder, resolve resolver, resolveApp appResolver) {
	builder.HandleRouteFunc("", backupAgentHeartbeatPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		handleHeartbeat(r.Context(), w, r, resolve)
	})

	builder.HandleRouteFunc("", backupAgentInstancesPath, func(w http.ResponseWriter, r *http.Request) {
		instanceID, tail, ok := parseInstanceSubroute(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		handleInstanceRoutes(r.Context(), w, r, resolve, resolveApp, instanceID, tail)
	})

	builder.HandleRouteFunc("", backupAgentHostsPath, func(w http.ResponseWriter, r *http.Request) {
		hostID, tail, ok := parseHostSubroute(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		handleHostRoutes(r.Context(), w, r, resolve, hostID, tail)
	})
}

func handleHeartbeat(ctx context.Context, w http.ResponseWriter, r *http.Request, _ resolver) {
	workerID, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}

	req := heartbeatRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"worker_id": workerID,
		"version":   strings.TrimSpace(req.Version),
		"ts":        time.Now().UTC().Format(time.RFC3339),
	})
	_ = ctx
}

func handleInstanceRoutes(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	resolveApp appResolver,
	instanceID string,
	tail string,
) {
	switch {
	case tail == "/runtime-sync-status" && r.Method == http.MethodPost:
		handleRuntimeSyncStatus(ctx, w, r, resolve, instanceID)
	case tail == "/disk-status" && r.Method == http.MethodPost:
		handleInstanceDiskStatus(ctx, w, r, resolve, instanceID)
	case tail == "/backups" && r.Method == http.MethodPost:
		handleBackupReport(ctx, w, r, resolve, instanceID)
	case tail == "/backups" && r.Method == http.MethodGet:
		handleBackupList(ctx, w, r, resolve, instanceID)
	case strings.HasPrefix(tail, "/backups/") && r.Method == http.MethodDelete:
		backupID := strings.TrimPrefix(tail, "/backups/")
		if backupID == "" || strings.Contains(backupID, "/") {
			http.NotFound(w, r)
			return
		}
		handleBackupDelete(ctx, w, r, resolve, instanceID, backupID)
	case strings.HasPrefix(tail, "/backups/") && r.Method == http.MethodPatch:
		backupID := strings.TrimPrefix(tail, "/backups/")
		if backupID == "" || strings.Contains(backupID, "/") {
			http.NotFound(w, r)
			return
		}
		handleBackupPatch(ctx, w, r, resolve, instanceID, backupID)
	case tail == "/storage-snapshots" && r.Method == http.MethodPost:
		handleStorageSnapshotCreate(ctx, w, r, resolve, resolveApp, instanceID)
	case tail == "/migrations/import" && r.Method == http.MethodPost:
		handleMigrationImport(ctx, w, r, resolve, resolveApp, instanceID)
	case tail == "/migrations/manifest" && r.Method == http.MethodGet:
		handleMigrationManifest(ctx, w, r, resolve, resolveApp, instanceID)
	case tail == "/health" && r.Method == http.MethodPost:
		handleInstanceHealth(ctx, w, r, resolve, instanceID)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func handleHostRoutes(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, hostID string, tail string) {
	switch {
	case tail == "/disk-status" && r.Method == http.MethodPost:
		handleHostDiskStatus(ctx, w, r, resolve, hostID)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func handleRuntimeSyncStatus(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string) {
	workerID, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}
	req := runtimeSyncStatusRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "clean" && status != "syncing" && status != "error" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"instance_id":          instanceID,
		"runtime_sync_status":  status,
		"last_runtime_sync_at": strings.TrimSpace(req.LastRuntimeSyncAt),
		"worker_id":            workerID,
	})
}

func handleHostDiskStatus(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, hostID string) {
	workerID, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}
	req := hostDiskStatusRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "ok" && status != "warning" && status != "critical" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Hosts.GetHost(ctx, hostID); err != nil {
		writeNotFoundOrError(w, "host", err)
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"host_id":         hostID,
		"status":          status,
		"checked_at":      req.CheckedAt,
		"used_bytes":      req.UsedBytes,
		"total_bytes":     req.TotalBytes,
		"available_bytes": req.AvailableBytes,
		"worker_id":       workerID,
	})
}

func handleInstanceDiskStatus(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string) {
	workerID, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}
	req := instanceDiskStatusRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "ok" && status != "warning" && status != "exceeded" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"instance_id": instanceID,
		"status":      status,
		"checked_at":  req.CheckedAt,
		"used_bytes":  req.UsedBytes,
		"limit_bytes": req.LimitBytes,
		"worker_id":   workerID,
	})
}

func handleBackupReport(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string) {
	workerID, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}
	req := backupReportRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	backupType, err := normalizeBackupType(req.Type)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	backupStatus, err := normalizeBackupStatus(req.Status)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s3Path := strings.TrimSpace(req.S3Path)
	if s3Path == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "s3_path is required"})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	instance, err := services.Instances.GetInstance(ctx, instanceID)
	if err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}
	group, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		writeNotFoundOrError(w, "group", err)
		return
	}

	meta := cloneMap(req.Meta)
	putMetaString(meta, "db_generation", req.DBGeneration)
	putMetaString(meta, "storage_provider", req.StorageProvider)
	putMetaString(meta, "bucket", req.Bucket)
	putMetaString(meta, "object_prefix", req.ObjectPrefix)
	putMetaString(meta, "litestream_generation", req.LitestreamGeneration)
	putMetaString(meta, "restore_timestamp", req.RestoreTimestamp)
	putMetaString(meta, "reported_by_worker", workerID)

	backup := &domain.Backup{
		UserID:       strings.TrimSpace(group.UserID),
		InstanceID:   instanceID,
		Type:         backupType,
		Status:       backupStatus,
		DBGeneration: strings.TrimSpace(req.DBGeneration),
		StoragePath:  s3Path,
		FileSize:     req.FileSize,
		Meta:         meta,
	}
	if backupStatus == domain.BackupStatusFailed {
		if message, ok := meta["error"].(string); ok {
			backup.ErrorMessage = strings.TrimSpace(message)
		}
	}
	backup, err = saveBackupReport(ctx, services, backup, strings.TrimSpace(req.BackupID), strings.TrimSpace(req.TaskID))
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"id":          backup.ID,
		"instance_id": instanceID,
		"type":        string(backup.Type),
		"status":      string(backup.Status),
		"created":     backup.CreatedAt.UTC().Format(time.RFC3339),
	})
}

func handleBackupList(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string) {
	_, _, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit"})
			return
		}
		if parsed > 500 {
			parsed = 500
		}
		limit = parsed
	}
	filterType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	filterStatus := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))

	rows, err := services.Backups.ListBackupsByInstance(ctx, instanceID, limit)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]backupItemResponse, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		rowType := string(row.Type)
		rowStatus := string(row.Status)
		if filterType != "" && rowType != filterType {
			continue
		}
		if filterStatus != "" && rowStatus != filterStatus {
			continue
		}
		held, err := backupTaskInProgress(ctx, services, row)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		retainUntil := ""
		if held {
			retainUntil = time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339)
		}
		items = append(items, backupItemResponse{
			ID:           row.ID,
			Type:         rowType,
			Status:       rowStatus,
			S3Path:       row.StoragePath,
			Bucket:       metaString(row.Meta, "bucket"),
			ObjectPrefix: metaString(row.Meta, "object_prefix"),
			Created:      row.CreatedAt.UTC().Format(time.RFC3339),
			RetainUntil:  retainUntil,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Created > items[j].Created
	})
	common.WriteJSON(w, http.StatusOK, backupListResponse{Items: items})
}

func handleBackupDelete(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string, backupID string) {
	_, _, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	backup, err := services.Backups.GetBackup(ctx, backupID)
	if err != nil {
		writeNotFoundOrError(w, "backup", err)
		return
	}
	if backup.InstanceID != instanceID {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup does not belong to instance"})
		return
	}

	held, err := backupTaskInProgress(ctx, services, backup)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if held {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "backup task is still in progress"})
		return
	}
	if err := services.Backups.DeleteBackup(ctx, backupID); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"id": backupID,
	})
}

func handleBackupPatch(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string, backupID string) {
	_, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}

	req := backupPatchRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}
	backup, err := services.Backups.GetBackup(ctx, backupID)
	if err != nil {
		writeNotFoundOrError(w, "backup", err)
		return
	}
	if backup.InstanceID != instanceID {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "backup does not belong to instance"})
		return
	}

	meta := cloneMap(backup.Meta)
	for key, value := range cloneMap(req.Meta) {
		meta[key] = value
	}
	for key, value := range cloneMap(req.MetaMerge) {
		meta[key] = value
	}
	backup.Meta = meta
	if err := services.Backups.SaveBackup(ctx, backup); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"id": backup.ID,
	})
}

func handleStorageSnapshotCreate(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	resolveApp appResolver,
	instanceID string,
) {
	_, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}
	req := storageSnapshotCreateRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	status := strings.ToLower(strings.TrimSpace(req.Status))
	switch status {
	case "draft", "active", "superseded", "failed":
	default:
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status"})
		return
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	switch source {
	case "initial", "backup", "restore", "clone":
	default:
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid source"})
		return
	}
	if strings.TrimSpace(req.Bucket) == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "bucket is required"})
		return
	}
	if strings.TrimSpace(req.ObjectPrefix) == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "object_prefix is required"})
		return
	}

	app := resolveCoreApp(resolveApp)
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}
	collection, err := app.FindCollectionByNameOrId("storage_snapshots")
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	nextNo, err := nextStorageSnapshotNo(ctx, app, instanceID)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	record := pbcore.NewRecord(collection)
	record.Set("instance", instanceID)
	record.Set("snapshot_no", nextNo)
	record.Set("status", status)
	record.Set("source", source)
	record.Set("backup", strings.TrimSpace(req.BackupID))
	record.Set("storage_provider", strings.TrimSpace(req.StorageProvider))
	record.Set("bucket", strings.TrimSpace(req.Bucket))
	record.Set("object_prefix", strings.TrimSpace(req.ObjectPrefix))
	record.Set("source_snapshot", strings.TrimSpace(req.SourceSnapshot))
	record.Set("notes", strings.TrimSpace(req.Notes))
	record.Set("meta", cloneMap(req.Meta))
	if strings.TrimSpace(req.WatermarkTS) != "" {
		record.Set("watermark_ts", strings.TrimSpace(req.WatermarkTS))
	}
	if err := app.SaveWithContext(ctx, record); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"id":                  record.Id,
		"instance_id":         instanceID,
		"snapshot_no":         nextNo,
		"storage_snapshot_id": record.Id,
	})
}

func handleMigrationImport(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	resolveApp appResolver,
	instanceID string,
) {
	workerID, body, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}
	req := migrationImportRequest{}
	if err := decodeJSONBody(body, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	migrationPath, err := normalizeMigrationPath(req.Path)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	content := req.Content
	if content == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "content is required"})
		return
	}
	size := int64(len([]byte(content)))
	if req.Size > 0 && req.Size != size {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "size does not match content length"})
		return
	}
	sum := sha256.Sum256([]byte(content))
	sha := hex.EncodeToString(sum[:])
	if expected := strings.ToLower(strings.TrimSpace(req.SHA256)); expected != "" && expected != sha {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "sha256 does not match content"})
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	app := resolveCoreApp(resolveApp)
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}

	versionRecord, draftCreated, err := resolveTargetVersion(ctx, app, instanceID, strings.TrimSpace(req.TargetVersionID), strings.TrimSpace(req.Source))
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "target version not found"})
		case errors.Is(err, errTargetVersionInvalid):
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}

	existingLink, err := findVersionArtifactByPath(ctx, app, versionRecord.Id, migrationPath)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if existingLink != nil {
		existingArtifactID := existingLink.GetString("artifact")
		if existingArtifactID != "" {
			existingArtifact, getErr := app.FindRecordById(artifactsCollection, existingArtifactID)
			if getErr == nil && existingArtifact != nil &&
				existingArtifact.GetString("sha256") == sha &&
				!existingArtifact.GetBool("is_deleted") {
				common.WriteJSON(w, http.StatusOK, map[string]any{
					"ok":          true,
					"reused":      true,
					"artifact_id": existingArtifact.Id,
					"draft_id":    versionRecord.Id,
					"draft_no":    versionRecord.GetInt("version_no"),
					"path":        migrationPath,
					"sha256":      sha,
					"size":        size,
				})
				return
			}
		}
	}

	artifactRecord, err := createMigrationArtifact(ctx, app, instanceID, migrationPath, content, sha, size)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	pathReplaced, err := upsertVersionArtifactPath(ctx, app, versionRecord.Id, artifactRecord.Id, migrationPath)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"reused":        false,
		"artifact_id":   artifactRecord.Id,
		"draft_id":      versionRecord.Id,
		"draft_no":      versionRecord.GetInt("version_no"),
		"draft_reused":  !draftCreated,
		"path_replaced": pathReplaced,
		"instance_id":   instanceID,
		"path":          migrationPath,
		"size":          size,
		"sha256":        sha,
		"source":        strings.TrimSpace(req.Source),
		"worker_id":     workerID,
	})
}

func handleMigrationManifest(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	resolve resolver,
	resolveApp appResolver,
	instanceID string,
) {
	_, _, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	app := resolveCoreApp(resolveApp)
	if app == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pocketbase app is not ready"})
		return
	}
	instance, err := services.Instances.GetInstance(ctx, instanceID)
	if err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	sourceVersion, sourceLabel, err := selectManifestSourceVersion(ctx, app, instance)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := []migrationManifestItem{}
	if sourceVersion != nil {
		links, err := listVersionArtifacts(ctx, app, sourceVersion.Id)
		if err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, link := range links {
			if link == nil {
				continue
			}
			targetPath := strings.TrimSpace(link.GetString("target_path"))
			if !strings.HasPrefix(targetPath, "pb_migrations/") {
				continue
			}
			artifactID := strings.TrimSpace(link.GetString("artifact"))
			if artifactID == "" {
				continue
			}
			artifact, err := app.FindRecordById(artifactsCollection, artifactID)
			if err != nil || artifact == nil {
				continue
			}
			if artifact.GetString("kind") != "migration" || artifact.GetBool("is_deleted") {
				continue
			}
			items = append(items, migrationManifestItem{
				Path:   targetPath,
				SHA256: strings.ToLower(strings.TrimSpace(artifact.GetString("sha256"))),
				Size:   int64(artifact.GetInt("size")),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Path < items[j].Path
	})

	sourceID := ""
	if sourceVersion != nil {
		sourceID = sourceVersion.Id
	}
	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"instance_id":    instanceID,
		"source_spec_id": sourceID,
		"source_version": sourceLabel,
		"items":          items,
	})
}

func handleInstanceHealth(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string) {
	workerID, _, ok := verifyWorkerRequest(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if _, err := services.Instances.GetInstance(ctx, instanceID); err != nil {
		writeNotFoundOrError(w, "instance", err)
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"instance_id": instanceID,
		"worker_id":   workerID,
		"ts":          time.Now().UTC().Format(time.RFC3339),
	})
}

func decodeJSONBody(body []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	return nil
}

func normalizeMigrationPath(raw string) (string, error) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return "", errors.New("path is required")
	}
	candidate = strings.ReplaceAll(candidate, "\\", "/")
	candidate = strings.TrimPrefix(candidate, "/")
	cleaned := path.Clean(candidate)
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", errors.New("invalid migration path")
	}
	if !strings.HasPrefix(cleaned, "pb_migrations/") {
		return "", errors.New("migration path must start with pb_migrations/")
	}
	return cleaned, nil
}

func resolveCoreApp(resolveApp appResolver) pbcore.App {
	if resolveApp == nil {
		return nil
	}
	return resolveApp()
}

func resolveTargetVersion(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	targetVersionID string,
	source string,
) (*pbcore.Record, bool, error) {
	if app == nil {
		return nil, false, errors.New("app is nil")
	}

	if targetVersionID != "" {
		record, err := app.FindRecordById(instanceVersionsCollection, targetVersionID)
		if err != nil {
			return nil, false, err
		}
		if record.GetString("instance") != instanceID {
			return nil, false, fmt.Errorf("%w: target_version_id does not belong to instance", errTargetVersionInvalid)
		}
		status := record.GetString("status")
		if status != "draft" && status != "active" {
			return nil, false, fmt.Errorf("%w: target_version_id must reference a draft or active version", errTargetVersionInvalid)
		}
		return record, false, nil
	}

	existingDraft, err := findLatestVersionByStatus(ctx, app, instanceID, "draft")
	if err != nil {
		return nil, false, err
	}
	if existingDraft != nil {
		return existingDraft, false, nil
	}

	nextNo, err := nextVersionNo(ctx, app, instanceID)
	if err != nil {
		return nil, false, err
	}

	col, err := app.FindCollectionByNameOrId(instanceVersionsCollection)
	if err != nil {
		return nil, false, err
	}
	record := pbcore.NewRecord(col)
	record.Set("instance", instanceID)
	record.Set("version_no", nextNo)
	record.Set("status", "draft")
	record.Set("source", fallbackSource(source))
	if err := app.SaveWithContext(ctx, record); err != nil {
		return nil, false, err
	}
	return record, true, nil
}

func fallbackSource(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "runtime_auto_migration"
	}
	if len(value) > 100 {
		return value[:100]
	}
	return value
}

func findLatestVersionByStatus(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	status string,
) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(instanceVersionsCollection).
		AndWhere(dbx.HashExp{"instance_versions.instance": instanceID}).
		AndWhere(dbx.HashExp{"instance_versions.status": status}).
		OrderBy("instance_versions.version_no DESC").
		OrderBy("instance_versions.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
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

func nextVersionNo(ctx context.Context, app pbcore.App, instanceID string) (int, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(instanceVersionsCollection).
		AndWhere(dbx.HashExp{"instance_versions.instance": instanceID}).
		OrderBy("instance_versions.version_no DESC").
		OrderBy("instance_versions.created DESC").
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
	current := rows[0].GetInt("version_no")
	if current < 1 {
		current = 1
	}
	return current + 1, nil
}

func findVersionArtifactByPath(ctx context.Context, app pbcore.App, versionID string, targetPath string) (*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionArtifactsCollection).
		AndWhere(dbx.HashExp{"version_artifacts.version": versionID}).
		AndWhere(dbx.HashExp{"version_artifacts.target_path": targetPath}).
		OrderBy("version_artifacts.created DESC").
		Limit(1)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0] == nil {
		return nil, nil
	}
	return rows[0], nil
}

func createMigrationArtifact(
	ctx context.Context,
	app pbcore.App,
	instanceID string,
	artifactPath string,
	content string,
	sha string,
	size int64,
) (*pbcore.Record, error) {
	col, err := app.FindCollectionByNameOrId(artifactsCollection)
	if err != nil {
		return nil, err
	}
	upload, err := filesystem.NewFileFromBytes([]byte(content), path.Base(artifactPath))
	if err != nil {
		return nil, err
	}
	record := pbcore.NewRecord(col)
	record.Set("instance", instanceID)
	record.Set("kind", "migration")
	record.Set("path", artifactPath)
	record.Set("file", upload)
	record.Set("sha256", sha)
	record.Set("size", size)
	record.Set("is_deleted", false)
	if err := app.SaveWithContext(ctx, record); err != nil {
		return nil, err
	}
	return record, nil
}

func upsertVersionArtifactPath(
	ctx context.Context,
	app pbcore.App,
	versionID string,
	artifactID string,
	targetPath string,
) (bool, error) {
	existing, err := findVersionArtifactByPath(ctx, app, versionID, targetPath)
	if err != nil {
		return false, err
	}
	if existing != nil {
		existing.Set("artifact", artifactID)
		if err := app.SaveWithContext(ctx, existing); err != nil {
			return false, err
		}
		return true, nil
	}

	col, err := app.FindCollectionByNameOrId(versionArtifactsCollection)
	if err != nil {
		return false, err
	}
	record := pbcore.NewRecord(col)
	record.Set("version", versionID)
	record.Set("artifact", artifactID)
	record.Set("target_path", targetPath)
	if err := app.SaveWithContext(ctx, record); err != nil {
		return false, err
	}
	return false, nil
}

func selectManifestSourceVersion(
	ctx context.Context,
	app pbcore.App,
	instance *domain.Instance,
) (*pbcore.Record, string, error) {
	if instance == nil {
		return nil, "", errors.New("instance is nil")
	}

	draft, err := findLatestVersionByStatus(ctx, app, instance.ID, "draft")
	if err != nil {
		return nil, "", err
	}
	if draft != nil {
		return draft, "draft", nil
	}

	current := strings.TrimSpace(instance.CurrentVersionID)
	if current != "" {
		active, err := app.FindRecordById(instanceVersionsCollection, current)
		if err == nil && active != nil && active.GetString("instance") == instance.ID {
			return active, "active", nil
		}
	}

	active, err := findLatestVersionByStatus(ctx, app, instance.ID, "active")
	if err != nil {
		return nil, "", err
	}
	if active != nil {
		return active, "active", nil
	}

	return nil, "", nil
}

func listVersionArtifacts(ctx context.Context, app pbcore.App, versionID string) ([]*pbcore.Record, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(versionArtifactsCollection).
		AndWhere(dbx.HashExp{"version_artifacts.version": versionID}).
		OrderBy("version_artifacts.target_path ASC").
		Limit(1000)
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func parseInstanceSubroute(path string) (instanceID string, tail string, ok bool) {
	if !strings.HasPrefix(path, backupAgentInstancesPath) {
		return "", "", false
	}
	rest := strings.TrimPrefix(path, backupAgentInstancesPath)
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		return "", "", false
	}
	id := strings.TrimSpace(parts[0])
	if id == "" {
		return "", "", false
	}
	return id, "/" + strings.Join(parts[1:], "/"), true
}

func parseHostSubroute(path string) (hostID string, tail string, ok bool) {
	if !strings.HasPrefix(path, backupAgentHostsPath) {
		return "", "", false
	}
	rest := strings.TrimPrefix(path, backupAgentHostsPath)
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		return "", "", false
	}
	id := strings.TrimSpace(parts[0])
	if id == "" {
		return "", "", false
	}
	return id, "/" + strings.Join(parts[1:], "/"), true
}

func normalizeBackupType(raw string) (domain.BackupType, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "manual":
		return domain.BackupTypeManual, nil
	case "final_on_stop":
		return domain.BackupTypeFinalOnStop, nil
	case "daily_full", "daily_full_snapshot", "litestream_snapshot":
		return domain.BackupTypeDailyFull, nil
	default:
		return "", errors.New("invalid backup type")
	}
}

func normalizeBackupStatus(raw string) (domain.BackupStatus, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pending":
		return domain.BackupStatusPending, nil
	case "completed":
		return domain.BackupStatusCompleted, nil
	case "failed":
		return domain.BackupStatusFailed, nil
	default:
		return "", errors.New("invalid backup status")
	}
}

func cloneMap(input map[string]any) map[string]any {
	if len(input) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func putMetaString(meta map[string]any, key string, value string) {
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	if key == "" || value == "" {
		return
	}
	meta[key] = value
}

func metaString(meta map[string]any, key string) string {
	if len(meta) == 0 {
		return ""
	}
	value, ok := meta[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	default:
		return strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(toJSON(typed)), `"`), `"`))
	}
}

func writeNotFoundOrError(w http.ResponseWriter, resource string, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		common.WriteJSON(w, http.StatusNotFound, map[string]string{"error": resource + " not found"})
		return
	}
	common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

func toJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}
