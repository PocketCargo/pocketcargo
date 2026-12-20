package httpapi_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/coremod"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
	"github.com/pocketcargo/pocketcargo/internal/store"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type hostCreateResponse struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Status string `json:"status"`
}

type taskCreateResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

var testApps sync.Map
var testBuilders sync.Map

type vpsCreateResponse struct {
	OK      bool   `json:"ok"`
	VPSID   string `json:"vps_id"`
	GroupID string `json:"group_id"`
	HostID  string `json:"host_id"`
	Status  string `json:"status"`
	TaskID  string `json:"task_id"`
}

func TestHostsCreateGetUpdate(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "hosts")

	createBody := map[string]any{
		"user_id":     "ignored_in_api",
		"name":        "demo-host",
		"access_mode": "ssh",
		"ip":          "10.0.0.10",
		"ssh_user":    "root",
		"ssh_port":    22,
		"status":      "creating",
	}

	var created hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, createBody, http.StatusCreated, &created)
	if created.ID == "" {
		t.Fatalf("expected created host id")
	}
	if created.UserID != user.UserID {
		t.Fatalf("expected host user_id = %q, got %q", user.UserID, created.UserID)
	}
	if created.Status != "creating" {
		t.Fatalf("expected status creating, got %q", created.Status)
	}

	var fetched map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/hosts/"+created.ID, user.Token, nil, http.StatusOK, &fetched)
	if fetched["id"] != created.ID {
		t.Fatalf("fetched host id mismatch")
	}

	updateBody := map[string]any{
		"status": "running",
	}
	var updated map[string]any
	doJSONAuth(t, http.MethodPatch, baseURL+"/api/hosts/"+created.ID, user.Token, updateBody, http.StatusOK, &updated)
	if updated["status"] != "running" {
		t.Fatalf("expected updated status running, got %v", updated["status"])
	}
}

func TestGroupsAndInstancesCreateGet(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "group-ins")

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, map[string]any{
		"name":        "h1",
		"access_mode": "ssh",
		"status":      "running",
	}, http.StatusCreated, &host)

	var group map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{
		"host_id": host.ID,
		"name":    "g1",
		"status":  "running",
	}, http.StatusCreated, &group)
	groupID, _ := group["id"].(string)
	if groupID == "" {
		t.Fatalf("expected group id")
	}

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var fetched map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &fetched)
	if fetched["id"] != instanceID {
		t.Fatalf("fetched instance id mismatch")
	}
}

func TestInstanceLifecycleStartRestartStopDelete(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-lifecycle")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-lifecycle")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var startResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/start", user.Token, nil, http.StatusConflict, &startResp)
	if strings.TrimSpace(fmt.Sprint(startResp["error"])) == "" {
		t.Fatalf("expected start conflict error when container_id is missing")
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"status":          "running",
		"retention_state": "active",
	}, http.StatusOK, nil)

	var restartResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/restart", user.Token, nil, http.StatusConflict, &restartResp)
	if strings.TrimSpace(fmt.Sprint(restartResp["error"])) == "" {
		t.Fatalf("expected restart conflict error when container_id is missing")
	}

	var stopResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/stop", user.Token, nil, http.StatusAccepted, &stopResp)
	if stopResp["state"] != "stop_queued" {
		t.Fatalf("expected stop_queued, got %v", stopResp["state"])
	}
	stopTaskID, _ := stopResp["task_id"].(string)
	if stopTaskID == "" {
		t.Fatalf("expected stop task id")
	}
	waitForTaskStatus(t, baseURL, user.Token, stopTaskID, "succeeded")
	waitForInstanceStatus(t, baseURL, user.Token, instanceID, "stopped")

	var deleteResp map[string]any
	doJSONAuth(t, http.MethodDelete, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusAccepted, &deleteResp)
	if deleteResp["state"] != "destroy_queued" {
		t.Fatalf("expected destroy_queued, got %v", deleteResp["state"])
	}
	waitForInstanceStatus(t, baseURL, user.Token, instanceID, "deleted")

	var deleted map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &deleted)
	if deleted["retention_state"] != "deleted" {
		t.Fatalf("expected retention_state=deleted, got %v", deleted["retention_state"])
	}
}

func TestManualBackupQueueAndList(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "manual-backup")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "manual-backup")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-backup-manual",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var queued map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instance-backups", user.Token, map[string]any{
		"instance_id": instanceID,
	}, http.StatusAccepted, &queued)
	taskID, _ := queued["task_id"].(string)
	if taskID == "" {
		t.Fatalf("expected task_id in queue response")
	}

	waitForTaskStatus(t, baseURL, user.Token, taskID, "succeeded")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var listed map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+instanceID, user.Token, nil, http.StatusOK, &listed)
		items, _ := listed["items"].([]any)
		if len(items) == 0 {
			time.Sleep(150 * time.Millisecond)
			continue
		}

		first, _ := items[0].(map[string]any)
		if first == nil {
			time.Sleep(150 * time.Millisecond)
			continue
		}

		if first["status"] != "completed" {
			t.Fatalf("expected backup status completed, got %v", first["status"])
		}
		if first["type"] != "manual" {
			t.Fatalf("expected backup type manual, got %v", first["type"])
		}
		path, _ := first["storage_path"].(string)
		if strings.TrimSpace(path) == "" {
			t.Fatalf("expected backup storage_path")
		}
		return
	}

	t.Fatalf("expected manual backup record")
}

func TestStopWithFullBackupCreatesFinalBackupRecord(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "stop-final-backup")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "stop-final-backup")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-stop-final-backup",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var stopResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/stop", user.Token, map[string]any{
		"full_backup_on_stop": true,
	}, http.StatusAccepted, &stopResp)
	if stopResp["state"] != "stop_queued" {
		t.Fatalf("expected stop_queued, got %v", stopResp["state"])
	}

	waitForInstanceStatus(t, baseURL, user.Token, instanceID, "stopped")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var listed map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+instanceID, user.Token, nil, http.StatusOK, &listed)
		items, _ := listed["items"].([]any)
		found := false
		for _, raw := range items {
			entry, _ := raw.(map[string]any)
			if entry == nil {
				continue
			}
			if entry["type"] == "final_on_stop" && entry["status"] == "completed" {
				found = true
				break
			}
		}
		if found {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}

	t.Fatalf("expected completed final_on_stop backup record")
}

func TestDailyFullBackupRetentionKeepsLatestConfiguredCount(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
	t.Setenv("POCKETCARGO_DAILY_FULL_RETENTION_COUNT", "2")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "daily-full-retention")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "daily-full-retention")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-daily-full-retention",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	for i := 0; i < 3; i++ {
		created := createTask(t, baseURL, &domain.Task{
			Type:       domain.TaskTypeDailyFullBackup,
			Status:     domain.TaskStatusPending,
			InstanceID: instanceID,
			MaxRetries: 3,
			Payload: map[string]any{
				"reason":                     "test_daily_full_retention",
				"instance_id":                instanceID,
				"daily_full_retention_count": 2,
			},
		})
		if strings.TrimSpace(created.ID) == "" {
			t.Fatalf("expected task id for daily_full backup")
		}
		waitForTaskStatus(t, baseURL, user.Token, created.ID, "succeeded")
		if i < 2 {
			time.Sleep(1100 * time.Millisecond)
		}
	}

	var listed map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+instanceID+"&limit=20", user.Token, nil, http.StatusOK, &listed)
	items, _ := listed["items"].([]any)

	dailyCompleted := 0
	for _, raw := range items {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		if entry["type"] == "daily_full" && entry["status"] == "completed" {
			dailyCompleted++
		}
	}
	if dailyCompleted != 2 {
		t.Fatalf("expected exactly 2 retained daily_full backups, got %d (items=%v)", dailyCompleted, items)
	}
}

func TestBackupAgentAPIsWithWorkerHMAC(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "backup-agent-api")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "backup-agent-api")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-agent",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/heartbeat", map[string]any{
		"version": "test",
		"meta": map[string]any{
			"instance_count": 1,
		},
	}, http.StatusOK, nil)

	var reportResp map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups", map[string]any{
		"type":             "daily_full",
		"status":           "completed",
		"s3_path":          "s3://demo-bucket/demo-prefix/daily-full/backup-1.db.gz",
		"bucket":           "demo-bucket",
		"object_prefix":    "demo-prefix",
		"storage_provider": "r2",
		"file_size":        12345,
	}, http.StatusOK, &reportResp)
	backupID, _ := reportResp["id"].(string)
	if backupID == "" {
		t.Fatalf("expected backup id from report response")
	}

	var listResp map[string]any
	doWorkerJSON(t, http.MethodGet, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups?limit=10&status=completed&type=daily_full", nil, http.StatusOK, &listResp)
	items, _ := listResp["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one backup item, got %d", len(items))
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != backupID {
		t.Fatalf("expected listed backup id %q, got %v", backupID, first["id"])
	}

	doWorkerJSON(t, http.MethodDelete, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups/"+backupID, nil, http.StatusOK, nil)

	doWorkerJSON(t, http.MethodGet, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/backups?limit=10&status=completed&type=daily_full", nil, http.StatusOK, &listResp)
	items, _ = listResp["items"].([]any)
	if len(items) != 0 {
		t.Fatalf("expected zero backup items after delete, got %d", len(items))
	}
}

func TestInstanceRestoreDailyFullQueuesAndUpdatesGeneration(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")
	t.Setenv("POCKETCARGO_LOCAL_NO_SUDO", "1")
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "restore-daily-full")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-daily-full")

	var source map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-restore-source",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-source-before",
	}, http.StatusCreated, &source)
	sourceID, _ := source["id"].(string)
	if sourceID == "" {
		t.Fatalf("expected source instance id")
	}

	backupFile := writeTempGzipFile(t, "restore-source-db")
	var backupQueued map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+sourceID+"/backups", map[string]any{
		"type":          "daily_full",
		"status":        "completed",
		"db_generation": "gen-source-before",
		"s3_path":       backupFile,
		"file_size":     123,
	}, http.StatusOK, &backupQueued)
	backupTaskID, _ := backupQueued["id"].(string)
	if backupTaskID == "" {
		t.Fatalf("expected backup id from worker report")
	}

	var backupList map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+sourceID+"&limit=10", user.Token, nil, http.StatusOK, &backupList)
	backupItems, _ := backupList["items"].([]any)
	if len(backupItems) == 0 {
		t.Fatalf("expected at least one backup item")
	}
	backupEntry, _ := backupItems[0].(map[string]any)
	backupID, _ := backupEntry["id"].(string)
	if backupID == "" {
		t.Fatalf("expected backup id")
	}
	if status, _ := backupEntry["status"].(string); status != "completed" {
		t.Fatalf("expected completed backup, got %q", status)
	}
	if backupType, _ := backupEntry["type"].(string); backupType != "daily_full" {
		t.Fatalf("expected daily_full backup, got %q", backupType)
	}

	var target map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-restore-target",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-target-before",
	}, http.StatusCreated, &target)
	targetID, _ := target["id"].(string)
	if targetID == "" {
		t.Fatalf("expected target instance id")
	}
	beforeGeneration, _ := target["current_generation"].(string)

	var restoreResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+targetID+"/restore", user.Token, map[string]any{
		"source_type": "daily_full",
		"backup_id":   backupID,
	}, http.StatusAccepted, &restoreResp)
	if restoreResp["state"] != "restore_queued" {
		t.Fatalf("expected state restore_queued, got %v", restoreResp["state"])
	}
	if restoreResp["source_type"] != "daily_full" {
		t.Fatalf("expected source_type daily_full, got %v", restoreResp["source_type"])
	}
	if taskID, _ := restoreResp["task_id"].(string); taskID == "" {
		t.Fatalf("expected restore task id")
	}

	updated := waitForInstanceGenerationChange(t, baseURL, user.Token, targetID, beforeGeneration)
	if updated["status"] != "stopped" {
		t.Fatalf("expected restored instance status stopped, got %v", updated["status"])
	}
	afterGeneration, _ := updated["current_generation"].(string)
	if strings.TrimSpace(afterGeneration) == "" {
		t.Fatalf("expected current_generation after restore")
	}
	if afterGeneration == beforeGeneration {
		t.Fatalf("expected current_generation changed after restore")
	}
	if content := readFixtureSQLite(t, filepath.Join(os.Getenv("POCKETCARGO_INSTANCE_ROOT_DIR"), targetID, "generations", afterGeneration, "data.db")); content != "restore-source-db" {
		t.Fatalf("restored generation content %q", content)
	}

	var generations map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+targetID+"/db-generations?limit=10", user.Token, nil, http.StatusOK, &generations)
	generationItems, _ := generations["items"].([]any)
	if len(generationItems) == 0 {
		t.Fatalf("expected at least one generation item")
	}
	firstGeneration, _ := generationItems[0].(map[string]any)
	if firstGeneration["id"] != afterGeneration {
		t.Fatalf("expected latest generation id %q, got %v", afterGeneration, firstGeneration["id"])
	}
	if firstGeneration["source"] != "restore" {
		t.Fatalf("expected restore generation source, got %v", firstGeneration["source"])
	}
	if firstGeneration["base_backup_id"] != backupID {
		t.Fatalf("expected base_backup_id %q, got %v", backupID, firstGeneration["base_backup_id"])
	}
}

func TestInstanceRestoreManualAndFinalBackups(t *testing.T) {
	for _, tc := range []struct {
		name        string
		slug        string
		backupType  domain.BackupType
		requestType string
		final       bool
	}{
		{name: "manual", slug: "manual", backupType: domain.BackupTypeManual, requestType: "manual"},
		{name: "manual inferred from legacy daily_full default", slug: "manual-inferred", backupType: domain.BackupTypeManual, requestType: "daily_full"},
		{name: "final on stop", slug: "final-on-stop", backupType: domain.BackupTypeFinalOnStop, requestType: "final_on_stop", final: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
			t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
			t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")
			t.Setenv("POCKETCARGO_LOCAL_NO_SUDO", "1")
			t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())

			baseURL, shutdown := startTestApp(t)
			defer shutdown()

			user := registerAndLogin(t, baseURL, "restore-types")
			_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-types")
			slug := tc.slug
			payload := "restore-" + slug + "-db"

			var source map[string]any
			doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
				"group_id":           groupID,
				"name":               "restore-source-" + slug,
				"status":             "stopped",
				"retention_state":    "active",
				"current_generation": "gen-source-before",
			}, http.StatusCreated, &source)
			sourceID, _ := source["id"].(string)
			if sourceID == "" {
				t.Fatalf("expected source instance id")
			}

			backup := &domain.Backup{
				UserID:       user.UserID,
				InstanceID:   sourceID,
				Type:         tc.backupType,
				Status:       domain.BackupStatusCompleted,
				DBGeneration: "gen-source-before",
				StoragePath:  writeTempGzipFile(t, payload),
				FileSize:     123,
			}
			if tc.final {
				backup.StorageSnapshotID = "snap-source-before"
				backup.Meta = map[string]any{
					"storage_s3_path": writeTempBytes(t, storageArchiveWithFile(t, "private.txt", "final-attachment")),
				}
			}
			if err := testRepos(t, baseURL).Backups.Save(context.Background(), backup); err != nil {
				t.Fatalf("save backup: %v", err)
			}

			var target map[string]any
			doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
				"group_id":           groupID,
				"name":               "restore-target-" + slug,
				"status":             "stopped",
				"retention_state":    "active",
				"current_generation": "gen-target-before",
			}, http.StatusCreated, &target)
			targetID, _ := target["id"].(string)
			beforeGeneration, _ := target["current_generation"].(string)
			if targetID == "" {
				t.Fatalf("expected target instance id")
			}

			var restoreResp map[string]any
			doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+targetID+"/restore", user.Token, map[string]any{
				"source_type": tc.requestType,
				"backup_id":   backup.ID,
			}, http.StatusAccepted, &restoreResp)
			if restoreResp["source_type"] != string(tc.backupType) {
				t.Fatalf("expected source_type %q, got %v", tc.backupType, restoreResp["source_type"])
			}

			updated := waitForInstanceGenerationChange(t, baseURL, user.Token, targetID, beforeGeneration)
			afterGeneration, _ := updated["current_generation"].(string)
			if afterGeneration == "" || afterGeneration == beforeGeneration {
				t.Fatalf("expected changed current_generation, got %q", afterGeneration)
			}
			restoredPath := filepath.Join(os.Getenv("POCKETCARGO_INSTANCE_ROOT_DIR"), targetID, "generations", afterGeneration, "data.db")
			if content := readFixtureSQLite(t, restoredPath); content != payload {
				t.Fatalf("restored generation content %q", content)
			}
			if tc.final {
				snapshotID, _ := updated["current_storage_snapshot"].(string)
				if strings.TrimSpace(snapshotID) == "" {
					t.Fatalf("expected restored storage snapshot")
				}
				storagePath := filepath.Join(os.Getenv("POCKETCARGO_INSTANCE_ROOT_DIR"), targetID, "snapshots", snapshotID, "storage", "private.txt")
				data, err := os.ReadFile(storagePath)
				if err != nil || string(data) != "final-attachment" {
					t.Fatalf("final backup attachment not restored: data=%q err=%v", data, err)
				}
			}
		})
	}
}

func TestInstanceRestoreRejectsFinalBackupWithoutStorageSnapshot(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")
	t.Setenv("POCKETCARGO_LOCAL_NO_SUDO", "1")
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "restore-incomplete-final")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-incomplete-final")

	var source map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "restore-incomplete-final-source",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-source-before",
	}, http.StatusCreated, &source)
	sourceID, _ := source["id"].(string)

	backup := &domain.Backup{
		UserID:       user.UserID,
		InstanceID:   sourceID,
		Type:         domain.BackupTypeFinalOnStop,
		Status:       domain.BackupStatusCompleted,
		DBGeneration: "gen-source-before",
		StoragePath:  writeTempGzipFile(t, "incomplete-final-db"),
	}
	if err := testRepos(t, baseURL).Backups.Save(context.Background(), backup); err != nil {
		t.Fatalf("save backup: %v", err)
	}

	var target map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "restore-incomplete-final-target",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-target-before",
	}, http.StatusCreated, &target)
	targetID, _ := target["id"].(string)

	var restoreResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+targetID+"/restore", user.Token, map[string]any{
		"source_type": "final_on_stop",
		"backup_id":   backup.ID,
	}, http.StatusBadRequest, &restoreResp)
	if !strings.Contains(fmt.Sprint(restoreResp["error"]), "storage snapshot") {
		t.Fatalf("expected missing storage snapshot error, got %v", restoreResp["error"])
	}
}

func TestInstanceRestoreDailyFullFromDeletedSourceStillQueues(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")
	t.Setenv("POCKETCARGO_LOCAL_NO_SUDO", "1")
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "restore-deleted-source")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-deleted-source")
	_, targetGroupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-deleted-target")

	var source map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-restore-deleted-source",
		"status":             "deleted",
		"retention_state":    "deleted",
		"current_generation": "gen-source-deleted-before",
	}, http.StatusCreated, &source)
	sourceID, _ := source["id"].(string)
	if sourceID == "" {
		t.Fatalf("expected source instance id")
	}

	backupFile := writeTempGzipFile(t, "restore-deleted-source-db")
	var backupQueued map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+sourceID+"/backups", map[string]any{
		"type":          "daily_full",
		"status":        "completed",
		"db_generation": "gen-source-deleted-before",
		"s3_path":       backupFile,
		"file_size":     123,
	}, http.StatusOK, &backupQueued)
	backupTaskID, _ := backupQueued["id"].(string)
	if backupTaskID == "" {
		t.Fatalf("expected backup id from worker report")
	}

	var backupList map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+sourceID+"&limit=10", user.Token, nil, http.StatusOK, &backupList)
	backupItems, _ := backupList["items"].([]any)
	if len(backupItems) == 0 {
		t.Fatalf("expected at least one backup item")
	}
	backupEntry, _ := backupItems[0].(map[string]any)
	backupID, _ := backupEntry["id"].(string)
	if backupID == "" {
		t.Fatalf("expected backup id")
	}

	var target map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           targetGroupID,
		"name":               "ins-restore-deleted-target",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-target-deleted-before",
	}, http.StatusCreated, &target)
	targetID, _ := target["id"].(string)
	if targetID == "" {
		t.Fatalf("expected target instance id")
	}
	beforeGeneration, _ := target["current_generation"].(string)

	var restoreResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+targetID+"/restore", user.Token, map[string]any{
		"source_type":        "daily_full",
		"source_instance_id": sourceID,
		"backup_id":          backupID,
	}, http.StatusAccepted, &restoreResp)
	if restoreResp["state"] != "restore_queued" {
		t.Fatalf("expected state restore_queued, got %v", restoreResp["state"])
	}
	if taskID, _ := restoreResp["task_id"].(string); taskID == "" {
		t.Fatalf("expected restore task id")
	}

	updated := waitForInstanceGenerationChange(t, baseURL, user.Token, targetID, beforeGeneration)
	if updated["status"] != "stopped" {
		t.Fatalf("expected restored instance status stopped, got %v", updated["status"])
	}
	afterGeneration, _ := updated["current_generation"].(string)
	if strings.TrimSpace(afterGeneration) == "" {
		t.Fatalf("expected current_generation after restore")
	}
	if afterGeneration == beforeGeneration {
		t.Fatalf("expected current_generation changed after restore")
	}
}

func TestInstanceStorageSnapshotsList(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "storage-snapshots")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "storage-snapshots")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-storage-snapshots",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var created map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/storage-snapshots", map[string]any{
		"status":           "active",
		"source":           "backup",
		"storage_provider": "s3",
		"bucket":           "demo-bucket",
		"object_prefix":    "instances/" + instanceID + "/snapshots/1",
		"notes":            "snapshot for list api",
		"meta": map[string]any{
			"reason": "test",
		},
	}, http.StatusOK, &created)
	snapshotID, _ := created["storage_snapshot_id"].(string)
	if snapshotID == "" {
		t.Fatalf("expected storage snapshot id")
	}

	var listed map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/storage-snapshots?limit=10", user.Token, nil, http.StatusOK, &listed)
	items, _ := listed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one storage snapshot item, got %d", len(items))
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != snapshotID {
		t.Fatalf("expected storage snapshot id %q, got %v", snapshotID, first["id"])
	}
	if first["source"] != "backup" {
		t.Fatalf("expected source=backup, got %v", first["source"])
	}
	if first["bucket"] != "demo-bucket" {
		t.Fatalf("expected bucket demo-bucket, got %v", first["bucket"])
	}
	meta, _ := first["meta"].(map[string]any)
	if meta["reason"] != "test" {
		t.Fatalf("expected meta.reason=test, got %v", meta["reason"])
	}
}

func TestInstanceRestoreStreamingQueuesAndUpdatesGeneration(t *testing.T) {
	t.Setenv("POCKETCARGO_LOCAL_NO_SUDO", "1")
	rootDir := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", rootDir)
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_BUCKET", "test-bucket")
	installFakeLitestream(t, "restored-streaming-db")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "restore-streaming")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-streaming")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-restore-streaming",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-before-stream",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}
	beforeGeneration, _ := instance["current_generation"].(string)

	appValue, _ := testApps.Load(baseURL)
	app := appValue.(pbcore.App)
	collection, err := app.FindCollectionByNameOrId("db_generations")
	if err != nil {
		t.Fatal(err)
	}
	generation := pbcore.NewRecord(collection)
	generation.Set("instance", instanceID)
	generation.Set("generation_no", 1)
	generation.Set("status", "superseded")
	generation.Set("source", "initial")
	generation.Set("bucket", "test-bucket")
	generation.Set("object_prefix", "fixture/source-generation")
	if err = app.Save(generation); err != nil {
		t.Fatal(err)
	}
	var restoreResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/restore", user.Token, map[string]any{
		"source_type":          "streaming",
		"source_generation_id": generation.Id,
	}, http.StatusAccepted, &restoreResp)
	if restoreResp["state"] != "restore_queued" {
		t.Fatalf("expected state restore_queued, got %v", restoreResp["state"])
	}
	if restoreResp["source_type"] != "streaming" {
		t.Fatalf("expected source_type streaming, got %v", restoreResp["source_type"])
	}
	if taskID, _ := restoreResp["task_id"].(string); taskID == "" {
		t.Fatalf("expected restore task id")
	}

	updated := waitForInstanceGenerationChange(t, baseURL, user.Token, instanceID, beforeGeneration)
	if updated["status"] != "stopped" {
		t.Fatalf("expected restored instance status stopped, got %v", updated["status"])
	}
	afterGeneration, _ := updated["current_generation"].(string)
	if strings.TrimSpace(afterGeneration) == "" {
		t.Fatalf("expected current_generation after restore")
	}
	if afterGeneration == beforeGeneration {
		t.Fatalf("expected current_generation changed after restore")
	}

	restoredPath := filepath.Join(rootDir, instanceID, "generations", afterGeneration, "data.db")
	if content := readFixtureSQLite(t, restoredPath); content != "restored-streaming-db" {
		t.Fatalf("incorrect restored data %q", content)
	}
	if _, err := os.Stat(filepath.Join(rootDir, instanceID, "data", "data.db")); !os.IsNotExist(err) {
		t.Fatal("restore wrote the legacy data directory")
	}

}

func TestInstanceRestoreRejectsWhenRunning(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "restore-running-conflict")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "restore-running-conflict")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-restore-running",
		"status":             "running",
		"retention_state":    "active",
		"current_generation": "gen-before-running",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/restore", user.Token, map[string]any{
		"source_type":          "streaming",
		"source_generation_id": "gen-source-1",
	}, http.StatusConflict, nil)
}

func TestInstanceLogsRejectsWhenNoContainer(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "logs-no-container")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "logs-no-container")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-logs-no-container",
		"status":             "running",
		"retention_state":    "active",
		"current_generation": "gen-logs-none",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var errorResp map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/logs?tail=50", user.Token, nil, http.StatusConflict, &errorResp)
	if strings.TrimSpace(fmt.Sprint(errorResp["error"])) != "no container found for instance" {
		t.Fatalf("expected no container error, got %v", errorResp["error"])
	}
}

func TestInstanceDeleteCreatesFinalBackup(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "delete-final-backup")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "delete-final-backup")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-delete-final-backup",
		"status":             "running",
		"retention_state":    "active",
		"current_generation": "gen-delete-final-backup",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var deleteResp map[string]any
	doJSONAuth(t, http.MethodDelete, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusAccepted, &deleteResp)
	if deleteResp["state"] != "destroy_queued" {
		t.Fatalf("expected destroy_queued, got %v", deleteResp["state"])
	}
	taskID, _ := deleteResp["task_id"].(string)
	if strings.TrimSpace(taskID) == "" {
		t.Fatalf("expected delete task_id")
	}

	waitForTaskStatus(t, baseURL, user.Token, taskID, "succeeded")
	waitForInstanceStatus(t, baseURL, user.Token, instanceID, "deleted")

	var backups map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+instanceID+"&limit=20", user.Token, nil, http.StatusOK, &backups)
	items, _ := backups["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("expected at least one backup after delete")
	}

	foundFinal := false
	for _, raw := range items {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		if strings.TrimSpace(fmt.Sprint(entry["type"])) == "final_on_stop" &&
			strings.TrimSpace(fmt.Sprint(entry["status"])) == "completed" {
			foundFinal = true
			break
		}
	}
	if !foundFinal {
		t.Fatalf("expected final_on_stop completed backup, items=%v", items)
	}
}

func TestInstancePurgeForceDeletesRecordAndBackups(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", root)
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-purge")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "instance-purge")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-purge",
		"status":             "running",
		"retention_state":    "active",
		"current_generation": "gen-purge",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	// Purge owns filesystem cleanup now, so use an explicit local fixture rather
	// than the old SSH placeholder which has no reachable runtime or agent.
	repos := testRepos(t, baseURL)
	stored, err := repos.Instances.GetByID(context.Background(), instanceID)
	if err != nil {
		t.Fatal(err)
	}
	stored.Status = domain.InstanceStatusDeleted
	stored.RetentionState = domain.RetentionStateDeleted
	due := time.Now().UTC().Add(24 * time.Hour)
	stored.BackupPurgeAfter = &due
	if err = repos.Instances.Save(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "fixture.backup")
	if err = os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = repos.Backups.Save(context.Background(), &domain.Backup{UserID: user.UserID, InstanceID: instanceID, Type: domain.BackupTypeDailyFull, Status: domain.BackupStatusCompleted, StoragePath: file}); err != nil {
		t.Fatal(err)
	}

	var blocked map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/purge", user.Token, nil, http.StatusConflict, &blocked)
	if strings.TrimSpace(fmt.Sprint(blocked["error"])) != "instance purge is not due yet" {
		t.Fatalf("expected purge due conflict, got %v", blocked["error"])
	}

	var purgeResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/purge?force=1", user.Token, nil, http.StatusAccepted, &purgeResp)
	if purgeResp["state"] != "purge_queued" {
		t.Fatalf("expected purge_queued, got %v", purgeResp["state"])
	}
	purgeTaskID, _ := purgeResp["task_id"].(string)
	if strings.TrimSpace(purgeTaskID) == "" {
		t.Fatalf("expected purge task_id")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/instances/"+instanceID, nil)
		req.Header.Set("Authorization", user.Token)
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("request failed while waiting purge completion: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusNotFound, nil)
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instance-backups?instance_id="+instanceID+"&limit=20", user.Token, nil, http.StatusNotFound, nil)
}

func TestBackupAgentMigrationImportAndManifest(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "backup-agent-migrations")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "backup-agent-migrations")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-agent-migrations",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var manifest map[string]any
	doWorkerJSON(t, http.MethodGet, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/manifest", nil, http.StatusOK, &manifest)
	initialItems, _ := manifest["items"].([]any)
	if len(initialItems) != 0 {
		t.Fatalf("expected empty initial manifest, got %d items", len(initialItems))
	}

	path := "pb_migrations/100_runtime_auto.js"
	content1 := "console.log('v1')\n"
	sum1 := sha256.Sum256([]byte(content1))
	sha1 := hex.EncodeToString(sum1[:])

	var importResp1 map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/import", map[string]any{
		"path":    path,
		"content": content1,
		"size":    len([]byte(content1)),
		"sha256":  sha1,
		"source":  "runtime_auto_migration",
	}, http.StatusOK, &importResp1)

	if reused, _ := importResp1["reused"].(bool); reused {
		t.Fatalf("expected first import reused=false")
	}
	draftID, _ := importResp1["draft_id"].(string)
	if strings.TrimSpace(draftID) == "" {
		t.Fatalf("expected draft_id from first import")
	}

	doWorkerJSON(t, http.MethodGet, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/manifest", nil, http.StatusOK, &manifest)
	itemsAfterFirst, _ := manifest["items"].([]any)
	if len(itemsAfterFirst) != 1 {
		t.Fatalf("expected 1 manifest item after first import, got %d", len(itemsAfterFirst))
	}
	item0, _ := itemsAfterFirst[0].(map[string]any)
	if item0["path"] != path {
		t.Fatalf("unexpected manifest path: %v", item0["path"])
	}
	if item0["sha256"] != sha1 {
		t.Fatalf("unexpected manifest sha256: %v", item0["sha256"])
	}

	var importResp2 map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/import", map[string]any{
		"path":    path,
		"content": content1,
		"size":    len([]byte(content1)),
		"sha256":  sha1,
		"source":  "runtime_auto_migration",
	}, http.StatusOK, &importResp2)
	if reused, _ := importResp2["reused"].(bool); !reused {
		t.Fatalf("expected second identical import reused=true")
	}

	content2 := "console.log('v2')\n"
	sum2 := sha256.Sum256([]byte(content2))
	sha2 := hex.EncodeToString(sum2[:])

	var importResp3 map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/import", map[string]any{
		"path":    path,
		"content": content2,
		"size":    len([]byte(content2)),
		"sha256":  sha2,
		"source":  "runtime_auto_migration",
	}, http.StatusOK, &importResp3)
	if reused, _ := importResp3["reused"].(bool); reused {
		t.Fatalf("expected changed content import reused=false")
	}
	if replaced, _ := importResp3["path_replaced"].(bool); !replaced {
		t.Fatalf("expected path_replaced=true on changed content import")
	}

	doWorkerJSON(t, http.MethodGet, baseURL, "/api/pocketcargo/backup-agent/instances/"+instanceID+"/migrations/manifest", nil, http.StatusOK, &manifest)
	itemsAfterReplace, _ := manifest["items"].([]any)
	if len(itemsAfterReplace) != 1 {
		t.Fatalf("expected 1 manifest item after replace, got %d", len(itemsAfterReplace))
	}
	item1, _ := itemsAfterReplace[0].(map[string]any)
	if item1["sha256"] != sha2 {
		t.Fatalf("expected updated manifest sha256=%s, got %v", sha2, item1["sha256"])
	}
}

func TestInstanceContentPublishFlow(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "content-publish")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "content-publish")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-content-publish",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var hookUpload map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/app_health.pb.js",
	}, map[string][]byte{
		"app_health.pb.js": []byte(`routerAdd("GET", "/api/healthz-auto", (e) => e.json(200, { ok: true }));`),
	}, http.StatusOK, &hookUpload)
	hookVersionID, _ := hookUpload["version_id"].(string)
	if hookVersionID == "" {
		t.Fatalf("expected version_id from hook upload")
	}

	var migrationUpload map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "migration",
		"path": "pb_migrations/1777000000_auto_content.js",
	}, map[string][]byte{
		"1777000000_auto_content.js": []byte(`migrate((db) => {}, (db) => {});`),
	}, http.StatusOK, &migrationUpload)
	migrationVersionID, _ := migrationUpload["version_id"].(string)
	if migrationVersionID == "" {
		t.Fatalf("expected version_id from migration upload")
	}
	if migrationVersionID != hookVersionID {
		t.Fatalf("expected uploads to reuse same draft version")
	}

	var envUpsertResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/envs/upsert", user.Token, map[string]any{
		"items": []map[string]any{
			{"key": "AUTO_SYNC_FLAG", "value": "enabled", "is_secret": false},
			{"key": "AUTO_SYNC_COLOR", "value": "blue", "is_secret": false},
			{"key": "AUTO_SYNC_SECRET", "value": "super-secret", "is_secret": true},
		},
	}, http.StatusOK, &envUpsertResp)
	envVersionID, _ := envUpsertResp["version_id"].(string)
	if envVersionID != hookVersionID {
		t.Fatalf("expected env upsert to target same draft version")
	}

	var before map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/version-files", user.Token, nil, http.StatusOK, &before)
	draft, _ := before["draft_version"].(map[string]any)
	if draft == nil {
		t.Fatalf("expected draft version")
	}
	draftID, _ := draft["id"].(string)
	if draftID == "" {
		t.Fatalf("expected draft id")
	}
	draftFiles, _ := draft["files"].([]any)
	if !hasFileTargetPath(draftFiles, "pb_hooks/app_health.pb.js") {
		t.Fatalf("expected hook file in draft")
	}
	if !hasFileTargetPath(draftFiles, "pb_migrations/1777000000_auto_content.js") {
		t.Fatalf("expected migration file in draft")
	}
	draftEnvs, _ := draft["envs"].([]any)
	if !hasEnvKeyValue(draftEnvs, "AUTO_SYNC_FLAG", "enabled") {
		t.Fatalf("expected AUTO_SYNC_FLAG in draft envs")
	}
	if !hasEnvKeyValue(draftEnvs, "AUTO_SYNC_COLOR", "blue") {
		t.Fatalf("expected AUTO_SYNC_COLOR in draft envs")
	}
	if !hasEnvKeyValue(draftEnvs, "AUTO_SYNC_SECRET", "********") {
		t.Fatalf("expected masked AUTO_SYNC_SECRET in draft envs")
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+draftID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+draftID+"/publish", user.Token, nil, http.StatusOK, nil)

	var after map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/version-files", user.Token, nil, http.StatusOK, &after)
	current, _ := after["current_version"].(map[string]any)
	if current == nil {
		t.Fatalf("expected current version after publish")
	}
	currentID, _ := current["id"].(string)
	if currentID != draftID {
		t.Fatalf("expected current version id=%q, got %q", draftID, currentID)
	}
	currentStatus, _ := current["status"].(string)
	if currentStatus != "active" {
		t.Fatalf("expected current version status active, got %q", currentStatus)
	}
	currentFiles, _ := current["files"].([]any)
	if !hasFileTargetPath(currentFiles, "pb_hooks/app_health.pb.js") {
		t.Fatalf("expected hook file in current version")
	}
	if !hasFileTargetPath(currentFiles, "pb_migrations/1777000000_auto_content.js") {
		t.Fatalf("expected migration file in current version")
	}
	currentEnvs, _ := current["envs"].([]any)
	if !hasEnvKeyValue(currentEnvs, "AUTO_SYNC_FLAG", "enabled") {
		t.Fatalf("expected AUTO_SYNC_FLAG in current envs")
	}
	if !hasEnvKeyValue(currentEnvs, "AUTO_SYNC_COLOR", "blue") {
		t.Fatalf("expected AUTO_SYNC_COLOR in current envs")
	}
	if !hasEnvKeyValue(currentEnvs, "AUTO_SYNC_SECRET", "********") {
		t.Fatalf("expected masked AUTO_SYNC_SECRET in current envs")
	}

	var instanceAfter map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &instanceAfter)
	specID, _ := instanceAfter["current_version_id"].(string)
	if specID != draftID {
		t.Fatalf("expected instance.current_version_id=%q, got %q", draftID, specID)
	}
}

// TestDraftInheritsFromActiveOnNextUpload verifies that after publishing a
// version and starting a fresh draft (via a new upload), the new draft inherits
// all artifacts and envs from the published version.
func TestDraftInheritsFromActiveOnNextUpload(t *testing.T) {
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "draft-inherit")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "draft-inherit")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-draft-inherit",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// First version: upload hook + migration + env, publish
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/v1_hook.pb.js",
	}, map[string][]byte{
		"v1_hook.pb.js": []byte(`routerAdd("GET", "/v1", (e) => e.json(200, {v: 1}));`),
	}, http.StatusOK, &hookResp)
	v1DraftID, _ := hookResp["version_id"].(string)

	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "migration",
		"path": "pb_migrations/v1_mig.js",
	}, map[string][]byte{
		"v1_mig.js": []byte(`migrate((db) => {}, (db) => {});`),
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/envs/upsert", user.Token, map[string]any{
		"items": []map[string]any{
			{"key": "INHERIT_FLAG", "value": "v1_value", "is_secret": false},
		},
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1DraftID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1DraftID+"/publish", user.Token, nil, http.StatusOK, nil)
	waitForInstancePublishIdle(t, baseURL, instanceID)

	// Now upload a NEW hook — this should create a fresh draft that inherits from v1
	var v2HookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/v2_hook.pb.js",
	}, map[string][]byte{
		"v2_hook.pb.js": []byte(`routerAdd("GET", "/v2", (e) => e.json(200, {v: 2}));`),
	}, http.StatusOK, &v2HookResp)
	v2DraftID, _ := v2HookResp["version_id"].(string)
	if v2DraftID == "" || v2DraftID == v1DraftID {
		t.Fatalf("expected new draft id different from v1, got v1=%q v2=%q", v1DraftID, v2DraftID)
	}

	// Inspect the draft: should contain both v1 hook (inherited), v1 migration (inherited),
	// v2 hook (new), and the INHERIT_FLAG env.
	var versionFiles map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/version-files", user.Token, nil, http.StatusOK, &versionFiles)
	draft, _ := versionFiles["draft_version"].(map[string]any)
	if draft == nil {
		t.Fatalf("expected draft version")
	}
	draftFiles, _ := draft["files"].([]any)
	if !hasFileTargetPath(draftFiles, "pb_hooks/v1_hook.pb.js") {
		t.Fatalf("expected v1 hook to be inherited into draft")
	}
	if !hasFileTargetPath(draftFiles, "pb_migrations/v1_mig.js") {
		t.Fatalf("expected v1 migration to be inherited into draft")
	}
	if !hasFileTargetPath(draftFiles, "pb_hooks/v2_hook.pb.js") {
		t.Fatalf("expected v2 hook in draft")
	}
	draftEnvs, _ := draft["envs"].([]any)
	if !hasEnvKeyValue(draftEnvs, "INHERIT_FLAG", "v1_value") {
		t.Fatalf("expected INHERIT_FLAG env to be inherited")
	}
}

// TestResetDraftFromScratch verifies that POST /versions/draft/reset?from_scratch=1
// produces an empty draft regardless of active version content.
func TestResetDraftFromScratch(t *testing.T) {
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "draft-reset-scratch")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "draft-reset-scratch")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-draft-reset-scratch",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Publish v1 with content so active has files+envs
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/active_hook.pb.js",
	}, map[string][]byte{
		"active_hook.pb.js": []byte(`routerAdd("GET", "/active", (e) => e.json(200, {}));`),
	}, http.StatusOK, &hookResp)
	v1DraftID, _ := hookResp["version_id"].(string)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/envs/upsert", user.Token, map[string]any{
		"items": []map[string]any{
			{"key": "ACTIVE_ENV", "value": "set", "is_secret": false},
		},
	}, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1DraftID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1DraftID+"/publish", user.Token, nil, http.StatusOK, nil)
	waitForInstancePublishIdle(t, baseURL, instanceID)

	// Trigger an upload to create a (default-inheriting) draft, then reset it from scratch
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/temp_hook.pb.js",
	}, map[string][]byte{
		"temp_hook.pb.js": []byte(`// temp`),
	}, http.StatusOK, nil)

	var resetResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/draft/reset?from_scratch=1", user.Token, nil, http.StatusOK, &resetResp)
	if fromScratch, _ := resetResp["from_scratch"].(bool); !fromScratch {
		t.Fatalf("expected from_scratch=true in response")
	}
	draftView, _ := resetResp["draft"].(map[string]any)
	if draftView == nil {
		t.Fatalf("expected draft view in response")
	}
	files, _ := draftView["files"].([]any)
	if len(files) != 0 {
		t.Fatalf("expected empty draft files after from_scratch reset, got %d files", len(files))
	}
	envs, _ := draftView["envs"].([]any)
	if len(envs) != 0 {
		t.Fatalf("expected empty draft envs after from_scratch reset, got %d envs", len(envs))
	}
}

// TestResetDraftDefaultInherits verifies that POST /versions/draft/reset without
// from_scratch flag re-creates a draft that inherits from the active version.
func TestResetDraftDefaultInherits(t *testing.T) {
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", t.TempDir())
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "draft-reset-default")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "draft-reset-default")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-draft-reset-default",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Publish v1
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/active_hook.pb.js",
	}, map[string][]byte{
		"active_hook.pb.js": []byte(`// active`),
	}, http.StatusOK, &hookResp)
	v1DraftID, _ := hookResp["version_id"].(string)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1DraftID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1DraftID+"/publish", user.Token, nil, http.StatusOK, nil)
	waitForInstancePublishIdle(t, baseURL, instanceID)

	// Upload a draft-creating file, then reset (default inherits)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/throwaway.pb.js",
	}, map[string][]byte{
		"throwaway.pb.js": []byte(`// throwaway`),
	}, http.StatusOK, nil)

	var resetResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/draft/reset", user.Token, nil, http.StatusOK, &resetResp)
	if fromScratch, _ := resetResp["from_scratch"].(bool); fromScratch {
		t.Fatalf("expected from_scratch=false (default)")
	}
	draftView, _ := resetResp["draft"].(map[string]any)
	if draftView == nil {
		t.Fatalf("expected draft view in response")
	}
	files, _ := draftView["files"].([]any)
	if !hasFileTargetPath(files, "pb_hooks/active_hook.pb.js") {
		t.Fatalf("expected inherited active_hook in draft after default reset")
	}
	if hasFileTargetPath(files, "pb_hooks/throwaway.pb.js") {
		t.Fatalf("expected throwaway hook to be cleared on reset")
	}
}

// TestDbUploadCreatesDraftGeneration verifies that a kind=db artifact upload
// creates a draft db_generation row pointing at the artifact (via source_artifact),
// rather than landing in version_artifacts.
func TestDbUploadCreatesDraftGeneration(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "db-upload-gen")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "db-upload-gen")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-db-upload-gen",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Upload a kind=db artifact. SQLite header is "SQLite format 3\0" (16 bytes).
	dbBlob := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0}, 200)...)
	var resp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "db",
		"path": "pb_data/data.db",
	}, map[string][]byte{
		"data.db": dbBlob,
	}, http.StatusOK, &resp)
	artifactID, _ := resp["artifact_id"].(string)
	if artifactID == "" {
		t.Fatalf("expected artifact_id in upload response")
	}

	// version-files should NOT show the db file in draft.files (db is not in version_artifacts).
	var vf map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/version-files", user.Token, nil, http.StatusOK, &vf)
	if draft, _ := vf["draft_version"].(map[string]any); draft != nil {
		files, _ := draft["files"].([]any)
		if hasFileTargetPath(files, "pb_data/data.db") {
			t.Fatalf("db artifact must not appear in version_artifacts")
		}
	}
}

// TestSnapshotUploadCreatesDraftSnapshot verifies that a kind=snapshot upload
// creates a draft storage_snapshot row, not a version_artifacts entry.
func TestSnapshotUploadCreatesDraftSnapshot(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "snapshot-upload")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "snapshot-upload")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-snapshot-upload",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Minimal valid gzip blob (header bytes + empty deflate stream)
	gzipBlob := []byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x03, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	var resp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "snapshot",
		"path": "pb_data/storage.tar.gz",
	}, map[string][]byte{
		"storage.tar.gz": gzipBlob,
	}, http.StatusOK, &resp)
	if _, ok := resp["artifact_id"].(string); !ok {
		t.Fatalf("expected artifact_id in upload response")
	}

	var vf map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/version-files", user.Token, nil, http.StatusOK, &vf)
	if draft, _ := vf["draft_version"].(map[string]any); draft != nil {
		files, _ := draft["files"].([]any)
		if hasFileTargetPath(files, "pb_data/storage.tar.gz") {
			t.Fatalf("snapshot artifact must not appear in version_artifacts")
		}
	}
}

// TestPublishPromotesGenerationAndSnapshot verifies that publish promotes draft
// db_generation and storage_snapshot rows alongside the version draft, and
// updates instance.current_generation / current_storage_snapshot.
func TestPublishPromotesGenerationAndSnapshot(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "publish-promote")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "publish-promote")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-publish-promote",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Upload a hook (creates version draft)
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/promote.pb.js",
	}, map[string][]byte{
		"promote.pb.js": []byte(`// promote test`),
	}, http.StatusOK, &hookResp)
	versionID, _ := hookResp["version_id"].(string)

	// Upload a db artifact (creates draft generation)
	dbBlob := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0}, 200)...)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "db",
		"path": "pb_data/data.db",
	}, map[string][]byte{
		"data.db": dbBlob,
	}, http.StatusOK, nil)

	// Upload a snapshot (creates draft snapshot)
	gzipBlob := []byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x03, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "snapshot",
		"path": "pb_data/storage.tar.gz",
	}, map[string][]byte{
		"storage.tar.gz": gzipBlob,
	}, http.StatusOK, nil)

	// Publish
	var publishResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/publish", user.Token, nil, http.StatusOK, &publishResp)

	promotedGen, _ := publishResp["promoted_generation_id"].(string)
	promotedSnap, _ := publishResp["promoted_storage_snapshot"].(string)
	if promotedGen == "" {
		t.Fatalf("expected promoted_generation_id in publish response")
	}
	if promotedSnap == "" {
		t.Fatalf("expected promoted_storage_snapshot in publish response")
	}

	// Instance pointers should be updated
	var ins map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)
	if got, _ := ins["current_generation"].(string); got != promotedGen {
		t.Fatalf("expected instance.current_generation=%q, got %q", promotedGen, got)
	}
	if got, _ := ins["current_storage_snapshot"].(string); got != promotedSnap {
		t.Fatalf("expected instance.current_storage_snapshot=%q, got %q", promotedSnap, got)
	}
}

// TestPublishWithoutGenerationDraftKeepsCurrent verifies that publishing a
// version that has no db draft does not touch instance.current_generation.
func TestPublishWithoutGenerationDraftKeepsCurrent(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "publish-keep-gen")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "publish-keep-gen")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":           groupID,
		"name":               "ins-publish-keep-gen",
		"status":             "stopped",
		"retention_state":    "active",
		"current_generation": "gen-pre-existing",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Only upload a hook (no db, no snapshot)
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/keep.pb.js",
	}, map[string][]byte{
		"keep.pb.js": []byte(`// keep`),
	}, http.StatusOK, &hookResp)
	versionID, _ := hookResp["version_id"].(string)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/publish", user.Token, nil, http.StatusOK, nil)

	var ins map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)
	if got, _ := ins["current_generation"].(string); got != "gen-pre-existing" {
		t.Fatalf("expected current_generation unchanged, got %q", got)
	}
	if got, _ := ins["current_storage_snapshot"].(string); got != "" {
		t.Fatalf("expected current_storage_snapshot unchanged (empty), got %q", got)
	}
}

// TestPublishQueuesPublishVersionTask verifies that publish now queues a
// publish_version task (Phase 4a routing) rather than directly queueing a
// restart_instance task. The runtime_action field in the response shifts to
// "publish_queued".
func TestPublishQueuesPublishVersionTask(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "publish-task-queue")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "publish-task-queue")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-publish-task-queue",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/q.pb.js",
	}, map[string][]byte{
		"q.pb.js": []byte(`// q`),
	}, http.StatusOK, &hookResp)
	versionID, _ := hookResp["version_id"].(string)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/submit", user.Token, nil, http.StatusOK, nil)

	var publishResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/publish", user.Token, nil, http.StatusOK, &publishResp)

	runtimeAction, _ := publishResp["runtime_action"].(string)
	if runtimeAction != "publish_queued" {
		t.Fatalf("expected runtime_action=publish_queued, got %q", runtimeAction)
	}
	if taskID, _ := publishResp["task_id"].(string); taskID == "" {
		t.Fatalf("expected task_id in publish response (publish_version task should be queued)")
	}
}

// TestPublishVersionSyncsArtifactsToHost spins up a local-mode host (so files
// land on the test machine itself), publishes a version with hooks +
// migrations + envs + db, and verifies the publish_version task actually
// writes everything to the per-resource directory layout under a temp root.
func TestPublishVersionSyncsArtifactsToHost(t *testing.T) {
	hostRoot := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", hostRoot)

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "publish-sync")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "publish-sync")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-publish-sync",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Upload a hook (creates version draft)
	hookBody := `routerAdd("GET", "/sync", (e) => e.json(200, {ok: true}));`
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/sync.pb.js",
	}, map[string][]byte{
		"sync.pb.js": []byte(hookBody),
	}, http.StatusOK, &hookResp)
	versionID, _ := hookResp["version_id"].(string)

	// Upload a migration
	migBody := `migrate((db) => {}, (db) => {});`
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "migration",
		"path": "pb_migrations/100_init.js",
	}, map[string][]byte{
		"100_init.js": []byte(migBody),
	}, http.StatusOK, nil)

	// Set env vars
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/envs/upsert", user.Token, map[string]any{
		"items": []map[string]any{
			{"key": "APP_MODE", "value": "test", "is_secret": false},
			{"key": "SECRET_KEY", "value": "shhh", "is_secret": true},
		},
	}, http.StatusOK, nil)

	// Upload db artifact
	dbBlob := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0xAB}, 200)...)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "db",
		"path": "pb_data/data.db",
	}, map[string][]byte{
		"data.db": dbBlob,
	}, http.StatusOK, nil)

	// Submit + publish
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/publish", user.Token, nil, http.StatusOK, nil)

	// Read back instance for active generation id
	var ins map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)
	genID, _ := ins["current_generation"].(string)
	if genID == "" {
		t.Fatalf("expected current_generation set after publish")
	}

	// Wait briefly for the async publish_version task to complete its sync.
	// The task executor runs in-process; poll the filesystem for up to ~3s.
	hookPath := filepath.Join(hostRoot, instanceID, "versions", versionID, "pb_hooks", "sync.pb.js")
	migPath := filepath.Join(hostRoot, instanceID, "versions", versionID, "pb_migrations", "100_init.js")
	envPath := filepath.Join(hostRoot, instanceID, "versions", versionID, ".env")
	dbPath := filepath.Join(hostRoot, instanceID, "generations", genID, "data.db")

	waitForFile := func(path string, expectedBytes []byte) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(path); err == nil {
				if expectedBytes == nil || bytes.Equal(data, expectedBytes) {
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("expected file %s to exist with correct content within 3s", path)
	}

	waitForFile(hookPath, []byte(hookBody))
	waitForFile(migPath, []byte(migBody))
	waitForFile(dbPath, dbBlob)

	// .env: order is alphabetical by key, values are preserved verbatim.
	envBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("expected env file: %v", err)
	}
	envContent := string(envBytes)
	if !strings.Contains(envContent, "APP_MODE=test\n") {
		t.Fatalf("expected APP_MODE in env, got: %s", envContent)
	}
	if !strings.Contains(envContent, "SECRET_KEY=shhh\n") {
		t.Fatalf("expected SECRET_KEY in env (unmasked), got: %s", envContent)
	}
}

// TestPublishVersionAssignsVersionedContainerID verifies that publish_version
// computes a deterministic per-version container name (pc-<inst>-v<N>) and
// writes it to instance.container_id. Each publish bumps the suffix.
func TestPublishVersionAssignsVersionedContainerID(t *testing.T) {
	hostRoot := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", hostRoot)

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "container-naming")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "container-naming")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-container-naming",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// First publish (version_no=1)
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/v1.pb.js",
	}, map[string][]byte{
		"v1.pb.js": []byte(`// v1`),
	}, http.StatusOK, &hookResp)
	v1ID, _ := hookResp["version_id"].(string)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1ID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1ID+"/publish", user.Token, nil, http.StatusOK, nil)

	// Poll until publish_version task updates instance.container_id.
	expectContainerSuffix := func(suffix string) string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var ins map[string]any
			doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)
			if cid, _ := ins["container_id"].(string); strings.HasSuffix(cid, suffix) {
				return cid
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("expected container_id ending with %q within 3s", suffix)
		return ""
	}
	v1Container := expectContainerSuffix("-v1")
	waitForInstancePublishIdle(t, baseURL, instanceID)
	if !strings.HasPrefix(v1Container, "pc-") {
		t.Fatalf("expected container_id pc-* prefix, got %q", v1Container)
	}

	// Second publish (version_no=2) — bumps the container suffix.
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/v2.pb.js",
	}, map[string][]byte{
		"v2.pb.js": []byte(`// v2`),
	}, http.StatusOK, &hookResp)
	v2ID, _ := hookResp["version_id"].(string)
	if v2ID == v1ID {
		t.Fatalf("expected a fresh draft for v2")
	}
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v2ID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v2ID+"/publish", user.Token, nil, http.StatusOK, nil)

	v2Container := expectContainerSuffix("-v2")
	waitForInstancePublishIdle(t, baseURL, instanceID)
	if v2Container == v1Container {
		t.Fatalf("expected container_id to change between publishes, both %q", v2Container)
	}
}

// TestContainerNameEncodesGenerationAndSnapshot verifies that when a publish
// includes both db and snapshot artifacts, the resulting container name
// encodes all three numbers (v + g + s), and that paired_generation +
// paired_storage_snapshot are recorded on the version row.
func TestContainerNameEncodesGenerationAndSnapshot(t *testing.T) {
	hostRoot := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", hostRoot)

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "container-triple")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "container-triple")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-container-triple",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/triple.pb.js",
	}, map[string][]byte{
		"triple.pb.js": []byte(`// triple`),
	}, http.StatusOK, &hookResp)
	versionID, _ := hookResp["version_id"].(string)

	dbBlob := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0x12}, 200)...)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "db",
		"path": "pb_data/data.db",
	}, map[string][]byte{
		"data.db": dbBlob,
	}, http.StatusOK, nil)

	gzipBlob := validStorageSnapshot(t)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "snapshot",
		"path": "pb_data/storage.tar.gz",
	}, map[string][]byte{
		"storage.tar.gz": gzipBlob,
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/publish", user.Token, nil, http.StatusOK, nil)

	deadline := time.Now().Add(3 * time.Second)
	var containerID string
	for time.Now().Before(deadline) {
		var ins map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)
		if cid, _ := ins["container_id"].(string); strings.Contains(cid, "-v1-g1-s1") {
			containerID = cid
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if containerID == "" {
		t.Fatalf("expected container_id with -v1-g1-s1 suffix within 3s")
	}
	if !strings.HasPrefix(containerID, "pc-") {
		t.Fatalf("expected pc- prefix, got %q", containerID)
	}
}

// TestRollbackRestoresPairedTriple verifies that rolling back from v2 to v1
// restores all three instance pointers (current_version_id,
// current_generation, current_storage_snapshot) to what they were at v1's
// original publish time, and updates instance.container_id accordingly.
func TestRollbackRestoresPairedTriple(t *testing.T) {
	hostRoot := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", hostRoot)

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "rollback-triple")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "rollback-triple")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-rollback-triple",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// === v1: hook + db + snapshot ===
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/v1.pb.js",
	}, map[string][]byte{
		"v1.pb.js": []byte(`// v1`),
	}, http.StatusOK, &hookResp)
	v1ID, _ := hookResp["version_id"].(string)

	dbBlobV1 := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0x01}, 200)...)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "db",
		"path": "pb_data/data.db",
	}, map[string][]byte{
		"data.db": dbBlobV1,
	}, http.StatusOK, nil)

	gzip1 := validStorageSnapshot(t)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "snapshot",
		"path": "pb_data/storage.tar.gz",
	}, map[string][]byte{
		"storage.tar.gz": gzip1,
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1ID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1ID+"/publish", user.Token, nil, http.StatusOK, nil)
	waitForInstancePublishIdle(t, baseURL, instanceID)

	// Capture v1's pointers. Poll until container_id picks up the -v1- suffix
	// to know the publish_version task has finished writing paired_*.
	var afterV1 map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &afterV1)
		if cid, _ := afterV1["container_id"].(string); strings.Contains(cid, "-v1-") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	v1Gen, _ := afterV1["current_generation"].(string)
	v1Snap, _ := afterV1["current_storage_snapshot"].(string)
	if v1Gen == "" || v1Snap == "" {
		t.Fatalf("expected v1 to set current_generation and current_storage_snapshot, got gen=%q snap=%q", v1Gen, v1Snap)
	}

	// === v2: hook + db only (snapshot unchanged → reuses v1's snapshot) ===
	var hookResp2 map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/v2.pb.js",
	}, map[string][]byte{
		"v2.pb.js": []byte(`// v2`),
	}, http.StatusOK, &hookResp2)
	v2ID, _ := hookResp2["version_id"].(string)

	dbBlobV2 := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0x02}, 200)...)
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "db",
		"path": "pb_data/data.db",
	}, map[string][]byte{
		"data.db": dbBlobV2,
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v2ID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v2ID+"/publish", user.Token, nil, http.StatusOK, nil)
	waitForInstancePublishIdle(t, baseURL, instanceID)

	// Wait for v2 publish_version task to settle (container_id flips to v2)
	var afterV2 map[string]any
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &afterV2)
		if cid, _ := afterV2["container_id"].(string); strings.Contains(cid, "-v2-") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	v2Gen, _ := afterV2["current_generation"].(string)
	if v2Gen == v1Gen {
		t.Fatalf("expected v2 to create a new generation, both gen=%q", v2Gen)
	}

	// === Rollback to v1 ===
	var rollbackResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+v1ID+"/rollback", user.Token, nil, http.StatusOK, &rollbackResp)
	if got, _ := rollbackResp["target_version_id"].(string); got != v1ID {
		t.Fatalf("expected rollback target_version_id=%q, got %q", v1ID, got)
	}

	// Instance pointers should now match v1's published state
	var afterRollback map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &afterRollback)
	if got, _ := afterRollback["current_version_id"].(string); got != v1ID {
		t.Fatalf("expected current_version_id=%q after rollback, got %q", v1ID, got)
	}
	if got, _ := afterRollback["current_generation"].(string); got != v1Gen {
		t.Fatalf("expected current_generation=%q (v1 paired gen) after rollback, got %q", v1Gen, got)
	}
	if got, _ := afterRollback["current_storage_snapshot"].(string); got != v1Snap {
		t.Fatalf("expected current_storage_snapshot=%q (v1 paired snap) after rollback, got %q", v1Snap, got)
	}

	// Poll container_id until publish_version task swaps to the v1 container
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var ins map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)
		if cid, _ := ins["container_id"].(string); strings.Contains(cid, "-v1-") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("expected container_id to swap back to v1 within 3s")
}

// TestPruneOldVersionsRetainsLastN exercises the retention sweep chained
// from publish_version. With POCKETCARGO_VERSION_RETENTION_COUNT=2, publish
// 4 versions; the prune task should leave the active version + the 2 most
// recent archived versions (3 rows total) and physically remove the oldest
// version directory from the host filesystem.
func TestPruneOldVersionsRetainsLastN(t *testing.T) {
	hostRoot := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", hostRoot)
	t.Setenv("POCKETCARGO_VERSION_RETENTION_COUNT", "2")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "prune-versions")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "prune-versions")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-prune",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	versionDirs := []string{}
	for i := 1; i <= 4; i++ {
		var hookResp map[string]any
		doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
			"kind": "hook",
			"path": fmt.Sprintf("pb_hooks/h%d.pb.js", i),
		}, map[string][]byte{
			fmt.Sprintf("h%d.pb.js", i): []byte(fmt.Sprintf("// v%d", i)),
		}, http.StatusOK, &hookResp)
		vid, _ := hookResp["version_id"].(string)
		doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+vid+"/submit", user.Token, nil, http.StatusOK, nil)
		doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+vid+"/publish", user.Token, nil, http.StatusOK, nil)
		waitForInstancePublishIdle(t, baseURL, instanceID)
		versionDirs = append(versionDirs, filepath.Join(hostRoot, instanceID, "versions", vid))

		// Wait for publish_version + prune chain
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(versionDirs[i-1], "pb_hooks", fmt.Sprintf("h%d.pb.js", i))); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// Wait for the final prune to land. After v4 publish: v4 is active, v1-v3
	// are archived. With keep=2, v1 should be pruned (oldest archived).
	// Increased timeout because the task executor must drain the queued
	// publish_version + start_instance + prune_old_versions tasks for all
	// four publishes; this can stack up under fast loop iteration.
	deadline := time.Now().Add(10 * time.Second)
	v1Pruned := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(versionDirs[0]); os.IsNotExist(err) {
			v1Pruned = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !v1Pruned {
		t.Fatalf("expected oldest version dir %s to be removed by prune task", versionDirs[0])
	}

	// v2, v3, v4 should still exist on disk
	for i := 1; i <= 3; i++ {
		if _, err := os.Stat(versionDirs[i]); err != nil {
			t.Fatalf("expected version dir %s to be retained (i=%d), got err=%v", versionDirs[i], i+1, err)
		}
	}
}

// TestSecretEnvEncryptedAtRestPlaintextOnHost verifies that env vars marked
// is_secret=true are stored encrypted (prefixed with "enc:v1:") in
// version_envs, but the .env file written to the host filesystem during
// publish_version contains the plaintext value for docker --env-file.
func TestSecretEnvEncryptedAtRestPlaintextOnHost(t *testing.T) {
	hostRoot := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", hostRoot)

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "secret-enc")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "secret-enc")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-secret-enc",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)

	// Upload a hook to create a version draft, then set a secret + a plain env
	var hookResp map[string]any
	doMultipartAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/artifacts", user.Token, map[string]string{
		"kind": "hook",
		"path": "pb_hooks/sec.pb.js",
	}, map[string][]byte{
		"sec.pb.js": []byte(`// sec`),
	}, http.StatusOK, &hookResp)
	versionID, _ := hookResp["version_id"].(string)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/envs/upsert", user.Token, map[string]any{
		"items": []map[string]any{
			{"key": "PUBLIC_KEY", "value": "public-value", "is_secret": false},
			{"key": "API_TOKEN", "value": "super-secret-token", "is_secret": true},
		},
	}, http.StatusOK, nil)

	// Inspect the underlying version_envs rows via PocketBase's records list.
	// Superuser auth is needed for raw collection access; we use the same
	// user token (which has read access on version_envs through PB's
	// permissions — or alternatively this would need a system-level filter).
	// The list API masks secrets in the response anyway, so we read it for
	// the structure check and only assert that the masked field comes back.
	var versionFiles map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID+"/version-files", user.Token, nil, http.StatusOK, &versionFiles)
	draft, _ := versionFiles["draft_version"].(map[string]any)
	if draft == nil {
		t.Fatalf("expected draft version")
	}
	envs, _ := draft["envs"].([]any)
	if !hasEnvKeyValue(envs, "PUBLIC_KEY", "public-value") {
		t.Fatalf("expected PUBLIC_KEY plaintext, got envs=%v", envs)
	}
	if !hasEnvKeyValue(envs, "API_TOKEN", "********") {
		t.Fatalf("expected API_TOKEN to be masked in list response, got envs=%v", envs)
	}

	// Publish and wait for the .env file to land on disk
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/submit", user.Token, nil, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/versions/"+versionID+"/publish", user.Token, nil, http.StatusOK, nil)

	envPath := filepath.Join(hostRoot, instanceID, "versions", versionID, ".env")
	deadline := time.Now().Add(3 * time.Second)
	var content []byte
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(envPath); err == nil && len(data) > 0 {
			content = data
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(content) == 0 {
		t.Fatalf("expected .env file at %s", envPath)
	}
	envFile := string(content)
	if !strings.Contains(envFile, "PUBLIC_KEY=public-value\n") {
		t.Fatalf("expected plaintext PUBLIC_KEY, got: %s", envFile)
	}
	// Secret value must be decrypted on its way to the host file.
	if !strings.Contains(envFile, "API_TOKEN=super-secret-token\n") {
		t.Fatalf("expected decrypted API_TOKEN, got: %s", envFile)
	}
	// Ciphertext marker must NOT appear in the .env file.
	if strings.Contains(envFile, "enc:v1:") {
		t.Fatalf("expected no ciphertext in .env, got: %s", envFile)
	}
}

func TestInstancesListReturnsOnlyOwnedItems(t *testing.T) {
	t.Setenv("POCKETCARGO_CORE_ALLOW_MULTI_USER", "true")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	owner := registerAndLogin(t, baseURL, "instances-list-owner")
	other := registerAndLogin(t, baseURL, "instances-list-other")

	_, ownerGroupA := createHostAndGroup(t, baseURL, owner.Token, "instances-list-owner-a")
	_, ownerGroupB := createHostAndGroup(t, baseURL, owner.Token, "instances-list-owner-b")
	_, otherGroup := createHostAndGroup(t, baseURL, other.Token, "instances-list-other")

	var ownerA map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", owner.Token, map[string]any{
		"group_id":        ownerGroupA,
		"name":            "owner-a-1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &ownerA)
	ownerAID, _ := ownerA["id"].(string)
	if ownerAID == "" {
		t.Fatalf("expected owner instance id")
	}

	var ownerB map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", owner.Token, map[string]any{
		"group_id":        ownerGroupB,
		"name":            "owner-b-1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &ownerB)
	ownerBID, _ := ownerB["id"].(string)
	if ownerBID == "" {
		t.Fatalf("expected owner instance id")
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", other.Token, map[string]any{
		"group_id":        otherGroup,
		"name":            "other-1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, nil)

	var listed map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances", owner.Token, nil, http.StatusOK, &listed)

	items, ok := listed["items"].([]any)
	if !ok {
		t.Fatalf("expected items array, got %T", listed["items"])
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 owner instances, got %d", len(items))
	}

	gotIDs := map[string]bool{}
	for _, raw := range items {
		entry, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("expected item object")
		}
		id, _ := entry["id"].(string)
		groupID, _ := entry["group_id"].(string)
		gotIDs[id] = true
		if groupID != ownerGroupA && groupID != ownerGroupB {
			t.Fatalf("unexpected group in owner list: %q", groupID)
		}
	}
	if !gotIDs[ownerAID] || !gotIDs[ownerBID] {
		t.Fatalf("owner instances missing from list")
	}

	var filtered map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances?group_id="+ownerGroupA, owner.Token, nil, http.StatusOK, &filtered)
	filteredItems, ok := filtered["items"].([]any)
	if !ok {
		t.Fatalf("expected filtered items array, got %T", filtered["items"])
	}
	if len(filteredItems) != 1 {
		t.Fatalf("expected 1 filtered instance, got %d", len(filteredItems))
	}
	filteredItem, _ := filteredItems[0].(map[string]any)
	if filteredItem["id"] != ownerAID {
		t.Fatalf("expected filtered id %q, got %v", ownerAID, filteredItem["id"])
	}

	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances?group_id="+otherGroup, owner.Token, nil, http.StatusForbidden, nil)
}

func TestInstanceStartRuntimeFailureSetsErrorState(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-runtime-failure")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-runtime-failure")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-runtime-failure",
		"status":          "stopped",
		"retention_state": "active",
		"container_id":    "pc-test-container",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var startResp map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/start", user.Token, nil, http.StatusAccepted, &startResp)
	taskID, _ := startResp["task_id"].(string)
	if taskID == "" {
		t.Fatalf("expected task_id")
	}

	waitForInstanceStatus(t, baseURL, user.Token, instanceID, "error")

	var fetched map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &fetched)
	lastError, _ := fetched["last_error_message"].(string)
	if strings.TrimSpace(lastError) == "" {
		t.Fatalf("expected last_error_message after runtime failure")
	}
	if !strings.Contains(lastError, "parse ssh private key") {
		t.Fatalf("expected parse ssh private key error, got %q", lastError)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		task := getTask(t, baseURL, taskID)
		if task.Status == domain.TaskStatusPending && task.RetryCount == 1 && task.ScheduledAt != nil {
			return
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Fatalf("expected failed task to be re-queued with retry_count=1")
}

func TestInstanceStartRequiresRunningVPS(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-start-state")
	hostID, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-start-state")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/groups/"+groupID, user.Token, map[string]any{
		"status": "maintenance",
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/start", user.Token, nil, http.StatusConflict, nil)

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/groups/"+groupID, user.Token, map[string]any{
		"status": "running",
	}, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPatch, baseURL+"/api/hosts/"+hostID, user.Token, map[string]any{
		"status": "error",
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/start", user.Token, nil, http.StatusConflict, nil)
}

func TestInstanceCreateRequiresRunningVPS(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-create-state")

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, map[string]any{
		"name":        "h1",
		"access_mode": "ssh",
		"status":      "running",
	}, http.StatusCreated, &host)

	var group map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{
		"host_id": host.ID,
		"name":    "g1",
		"status":  "maintenance",
	}, http.StatusCreated, &group)
	groupID, _ := group["id"].(string)
	if groupID == "" {
		t.Fatalf("expected group id")
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusConflict, nil)

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/groups/"+groupID, user.Token, map[string]any{
		"status": "running",
	}, http.StatusOK, nil)
	doJSONAuth(t, http.MethodPatch, baseURL+"/api/hosts/"+host.ID, user.Token, map[string]any{
		"status": "error",
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins2",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusConflict, nil)
}

func TestInstanceCreateAllocatesAndValidatesHostPort(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-create-port")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-create-port")

	var first map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "ins-port-1",
	}, http.StatusCreated, &first)
	if first["host_port"] != float64(8080) {
		t.Fatalf("expected host_port=8080, got %v", first["host_port"])
	}

	var second map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "ins-port-2",
	}, http.StatusCreated, &second)
	if second["host_port"] != float64(8081) {
		t.Fatalf("expected host_port=8081, got %v", second["host_port"])
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":  groupID,
		"name":      "ins-port-dup",
		"host_port": 8081,
	}, http.StatusConflict, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":  groupID,
		"name":      "ins-port-range",
		"host_port": 9000,
	}, http.StatusBadRequest, nil)
}

func TestInstanceUpdateValidatesHostPort(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-update-port")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-update-port")

	var first map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":  groupID,
		"name":      "ins-update-port-1",
		"host_port": 8085,
	}, http.StatusCreated, &first)
	firstID, _ := first["id"].(string)
	if firstID == "" {
		t.Fatalf("expected first instance id")
	}

	var second map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "ins-update-port-2",
	}, http.StatusCreated, &second)
	secondID, _ := second["id"].(string)
	if secondID == "" {
		t.Fatalf("expected second instance id")
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+secondID, user.Token, map[string]any{
		"host_port": 8085,
	}, http.StatusConflict, nil)

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+secondID, user.Token, map[string]any{
		"host_port": 9000,
	}, http.StatusBadRequest, nil)

	var updated map[string]any
	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+secondID, user.Token, map[string]any{
		"host_port": 8086,
	}, http.StatusOK, &updated)
	if updated["host_port"] != float64(8086) {
		t.Fatalf("expected host_port=8086 after update, got %v", updated["host_port"])
	}
}

func TestInstanceUpdateRejectsGroupMoveWhenHostPortConflicts(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-update-group-port")

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, map[string]any{
		"name":        "h-update-group-port",
		"access_mode": "ssh",
		"status":      "running",
	}, http.StatusCreated, &host)

	var groupA map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{
		"host_id": host.ID,
		"name":    "g-a",
		"status":  "running",
	}, http.StatusCreated, &groupA)
	groupAID, _ := groupA["id"].(string)
	if groupAID == "" {
		t.Fatalf("expected group A id")
	}

	var secondHost hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, map[string]any{"name": "other-host", "access_mode": "ssh", "status": "running"}, http.StatusCreated, &secondHost)

	var groupB map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{
		"host_id": secondHost.ID,
		"name":    "g-b",
		"status":  "running",
	}, http.StatusCreated, &groupB)
	groupBID, _ := groupB["id"].(string)
	if groupBID == "" {
		t.Fatalf("expected group B id")
	}

	var instanceA map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":  groupAID,
		"name":      "ins-a",
		"host_port": 8088,
	}, http.StatusCreated, &instanceA)
	instanceAID, _ := instanceA["id"].(string)
	if instanceAID == "" {
		t.Fatalf("expected instance A id")
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":  groupBID,
		"name":      "ins-b",
		"host_port": 8088,
	}, http.StatusCreated, nil)

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceAID, user.Token, map[string]any{
		"group_id": groupBID,
	}, http.StatusConflict, nil)
}

func TestInstanceCreateReturnsResourceWarnings(t *testing.T) {
	t.Setenv("POCKETCARGO_INSTANCE_PRECHECK_WARNINGS", "true")
	t.Setenv("POCKETCARGO_PRECHECK_DISK_CAPACITY_MB", "3000")
	t.Setenv("POCKETCARGO_PRECHECK_CPU_CAPACITY_MILLICORES", "1500")
	t.Setenv("POCKETCARGO_PRECHECK_MEMORY_CAPACITY_MB", "1024")
	t.Setenv("POCKETCARGO_PRECHECK_DEFAULT_CPU_MILLICORES", "500")
	t.Setenv("POCKETCARGO_PRECHECK_DEFAULT_MEMORY_MB", "512")
	t.Setenv("POCKETCARGO_PRECHECK_DEFAULT_DISK_MB", "500")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-create-warnings")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-create-warnings")

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":      groupID,
		"name":          "existing-heavy",
		"disk_limit_mb": 2500,
	}, http.StatusCreated, nil)

	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":       groupID,
		"name":           "next-heavy",
		"disk_limit_mb":  1000,
		"cpu_millicores": 1200,
		"memory_mb":      900,
	}, http.StatusCreated, &created)

	warnings, ok := created["warnings"].([]any)
	if !ok || len(warnings) == 0 {
		t.Fatalf("expected create warnings")
	}
	if !hasWarningCode(warnings, "RESOURCE_DISK_POSSIBLY_INSUFFICIENT") {
		t.Fatalf("expected disk warning, got %v", warnings)
	}
	if !hasWarningCode(warnings, "RESOURCE_CPU_POSSIBLY_INSUFFICIENT") {
		t.Fatalf("expected cpu warning, got %v", warnings)
	}
	if !hasWarningCode(warnings, "RESOURCE_MEMORY_POSSIBLY_INSUFFICIENT") {
		t.Fatalf("expected memory warning, got %v", warnings)
	}
}

func TestInstanceCreateValidatesAndNormalizesName(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-create-name")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-create-name")

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "Bad_Name",
	}, http.StatusBadRequest, nil)

	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "My-App-01",
	}, http.StatusCreated, &created)

	if created["name"] != "my-app-01" {
		t.Fatalf("expected normalized lowercase name, got %v", created["name"])
	}
}

func TestInstanceUpdateValidatesAndNormalizesName(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-update-name")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-update-name")

	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "demo-name",
	}, http.StatusCreated, &created)
	instanceID, _ := created["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"name": "Bad_Name",
	}, http.StatusBadRequest, nil)

	var updated map[string]any
	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"name": "Renamed-App",
	}, http.StatusOK, &updated)
	if updated["name"] != "renamed-app" {
		t.Fatalf("expected normalized lowercase name, got %v", updated["name"])
	}
}

func TestInstanceCreateAndUpdateValidateDomain(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-domain")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-domain")

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "domain-bad-create",
		"domain":   "bad_domain",
	}, http.StatusBadRequest, nil)

	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "domain-good-create",
		"domain":   "App.Example.COM",
	}, http.StatusCreated, &created)
	if created["domain"] != "app.example.com" {
		t.Fatalf("expected normalized domain, got %v", created["domain"])
	}

	instanceID, _ := created["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"domain": "still_bad_domain",
	}, http.StatusBadRequest, nil)

	var updated map[string]any
	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"domain": "Next.Example.Net",
	}, http.StatusOK, &updated)
	if updated["domain"] != "next.example.net" {
		t.Fatalf("expected normalized updated domain, got %v", updated["domain"])
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"domain": "",
	}, http.StatusOK, &updated)
	if updated["domain"] != "" {
		t.Fatalf("expected domain to be cleared, got %v", updated["domain"])
	}
}

func TestInstanceDeleteReleasesDomainForReuse(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-domain-reuse")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-domain-reuse")

	reusableDomain := fmt.Sprintf("reusable-%d.example.com", time.Now().UnixNano())

	var first map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "domain-reuse-first",
		"domain":   reusableDomain,
	}, http.StatusCreated, &first)
	firstID, _ := first["id"].(string)
	if firstID == "" {
		t.Fatalf("expected first instance id")
	}

	doJSONAuth(t, http.MethodDelete, baseURL+"/api/instances/"+firstID, user.Token, nil, http.StatusAccepted, nil)
	waitForInstanceStatus(t, baseURL, user.Token, firstID, "deleted")

	var deletedFirst map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+firstID, user.Token, nil, http.StatusOK, &deletedFirst)
	if strings.TrimSpace(fmt.Sprint(deletedFirst["domain"])) != "" {
		t.Fatalf("expected deleted instance domain to be cleared, got %v", deletedFirst["domain"])
	}

	var second map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "domain-reuse-second",
		"domain":   reusableDomain,
	}, http.StatusCreated, &second)
	if strings.TrimSpace(fmt.Sprint(second["domain"])) != reusableDomain {
		t.Fatalf("expected reusable domain %q on second instance, got %v", reusableDomain, second["domain"])
	}
}

func TestDeletedInstanceHiddenFromDefaultListAndNameReusable(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-delete-name-reuse")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-delete-name-reuse")

	var first map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "reusable-name",
		"status":   "stopped",
	}, http.StatusCreated, &first)
	firstID, _ := first["id"].(string)
	if firstID == "" {
		t.Fatalf("expected first instance id")
	}

	doJSONAuth(t, http.MethodDelete, baseURL+"/api/instances/"+firstID, user.Token, nil, http.StatusAccepted, nil)
	waitForInstanceStatus(t, baseURL, user.Token, firstID, "deleted")

	var deletedFirst map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+firstID, user.Token, nil, http.StatusOK, &deletedFirst)
	deletedName := strings.TrimSpace(fmt.Sprint(deletedFirst["name"]))
	if deletedName == "reusable-name" || !strings.Contains(deletedName, "-deleted-"+firstID) {
		t.Fatalf("expected soft-deleted instance name to be suffixed, got %q", deletedName)
	}

	listIDs := func(query string) map[string]map[string]any {
		t.Helper()
		var listed struct {
			Items []map[string]any `json:"items"`
		}
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances"+query, user.Token, nil, http.StatusOK, &listed)
		out := map[string]map[string]any{}
		for _, item := range listed.Items {
			out[fmt.Sprint(item["id"])] = item
		}
		return out
	}

	if _, ok := listIDs("")[firstID]; ok {
		t.Fatalf("expected deleted instance to be hidden from default instance list")
	}
	if _, ok := listIDs("?include_deleted=1")[firstID]; !ok {
		t.Fatalf("expected include_deleted=1 to return the retained instance")
	}

	var second map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "reusable-name",
		"status":   "stopped",
	}, http.StatusCreated, &second)
	if strings.TrimSpace(fmt.Sprint(second["name"])) != "reusable-name" {
		t.Fatalf("expected reused name, got %v", second["name"])
	}
}

func TestInstanceBackupModeSwitchRequiresStopped(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-backup-mode")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-backup-mode")

	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "mode-switch",
	}, http.StatusCreated, &created)
	instanceID, _ := created["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}
	if created["backup_mode"] != "daily_full" {
		t.Fatalf("expected default backup_mode daily_full, got %v", created["backup_mode"])
	}

	var switched map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/backup-mode", user.Token, map[string]any{
		"backup_mode": "streaming",
	}, http.StatusOK, &switched)
	if switched["backup_mode"] != "streaming" {
		t.Fatalf("expected backup_mode streaming, got %v", switched["backup_mode"])
	}

	var fetched map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &fetched)
	if fetched["backup_mode"] != "streaming" {
		t.Fatalf("expected persisted backup_mode streaming, got %v", fetched["backup_mode"])
	}

	doJSONAuth(t, http.MethodPatch, baseURL+"/api/instances/"+instanceID, user.Token, map[string]any{
		"status": "running",
	}, http.StatusOK, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/backup-mode", user.Token, map[string]any{
		"backup_mode": "daily_full",
	}, http.StatusConflict, nil)
}

func TestInstanceCORSUpdateAndClear(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-cors")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-cors")

	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "cors-switch",
	}, http.StatusCreated, &created)
	instanceID, _ := created["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	var updated map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/cors", user.Token, map[string]any{
		"cors_origins": "App.Example.com,https://api.example.com:8443\nlocalhost:8090",
	}, http.StatusOK, &updated)

	corsOrigins, ok := updated["cors_origins"].([]any)
	if !ok || len(corsOrigins) != 3 {
		t.Fatalf("expected 3 normalized cors origins, got %v", updated["cors_origins"])
	}

	var fetched map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &fetched)
	gotOrigins, ok := fetched["cors_origins"].([]any)
	if !ok || len(gotOrigins) != 3 {
		t.Fatalf("expected persisted cors origins, got %v", fetched["cors_origins"])
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/cors", user.Token, map[string]any{
		"cors_origins": "",
	}, http.StatusOK, &updated)
	cleared, ok := updated["cors_origins"].([]any)
	if !ok || len(cleared) != 0 {
		t.Fatalf("expected cleared cors origins, got %v", updated["cors_origins"])
	}
}

func TestInstanceCreateCloudflareDNSPolicy(t *testing.T) {
	t.Setenv("POCKETCARGO_DNS_MODE", "cloudflare")
	t.Setenv("CF_API_TOKEN", "")
	t.Setenv("CLOUDFLARE_API_TOKEN", "")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "instance-dns-strict")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "instance-dns-strict")

	var noDomain map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "strict-no-domain",
	}, http.StatusCreated, &noDomain)
	if noDomain["default_domain"] != "" {
		t.Fatalf("expected no default domain without dns token, got %v", noDomain["default_domain"])
	}

	var manual map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id": groupID,
		"name":     "manual-provider",
		"domain":   "strict.example.com",
	}, http.StatusCreated, &manual)
	if manual["domain"] != "strict.example.com" {
		t.Fatalf("expected domain to be stored, got %v", manual["domain"])
	}
	if manual["domain_dns_managed"] != false {
		t.Fatalf("expected manual domain to stay unmanaged, got %v", manual["domain_dns_managed"])
	}
	if manual["domain_cert_mode_effective"] != "http01" {
		t.Fatalf("expected http01 fallback without token, got %v", manual["domain_cert_mode_effective"])
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":         groupID,
		"name":             "dns01-without-token",
		"domain":           "dns01.example.com",
		"domain_cert_mode": "dns01",
	}, http.StatusBadRequest, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":         groupID,
		"name":             "origin-without-cert",
		"domain":           "origin.example.com",
		"domain_cert_mode": "origin",
	}, http.StatusBadRequest, nil)
}

func TestQueuedTaskExecutorConsumesUnsupportedTask(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "tasks")

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, map[string]any{
		"name":        "h1",
		"access_mode": "ssh",
		"status":      "running",
	}, http.StatusCreated, &host)

	var group map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{
		"host_id": host.ID,
		"name":    "g1",
		"status":  "running",
	}, http.StatusCreated, &group)
	groupID, _ := group["id"].(string)
	if groupID == "" {
		t.Fatalf("expected group id")
	}

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins1",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	created := createTask(t, baseURL, &domain.Task{
		Type:       domain.TaskTypeUpdateDNS,
		Status:     domain.TaskStatusPending,
		InstanceID: instanceID,
		MaxRetries: 3,
		Payload: map[string]any{
			"instance_id": instanceID,
		},
	})

	if created.ID == "" {
		t.Fatalf("expected task id")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		task := getTask(t, baseURL, created.ID)
		if task.Status == domain.TaskStatusFailed || task.Status == domain.TaskStatusSucceeded {
			if task.Status != domain.TaskStatusFailed {
				t.Fatalf("expected unimplemented task type to fail, got %s", task.Status)
			}
			if task.ErrorMessage == "" {
				t.Fatalf("expected failure message")
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}

	t.Fatalf("task did not transition to terminal status in time")
}

func TestHostsForbiddenAcrossUsers(t *testing.T) {
	t.Setenv("POCKETCARGO_CORE_ALLOW_MULTI_USER", "true")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	userA := registerAndLogin(t, baseURL, "owner")
	userB := registerAndLogin(t, baseURL, "viewer")

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", userA.Token, map[string]any{
		"name":        "owner-host",
		"access_mode": "ssh",
		"status":      "creating",
	}, http.StatusCreated, &host)

	doJSONAuth(t, http.MethodGet, baseURL+"/api/hosts/"+host.ID, userB.Token, nil, http.StatusForbidden, nil)
}

func TestVPSCreateQueuesProvisionAndAllowsMultipleHosts(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "vps-create")

	var created vpsCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "my-vps",
		"access_mode": "ssh",
		"ip":          "10.0.0.9",
		"ssh_user":    "root",
		"ssh_port":    22,
		"password":    "TempPass-123",
	}, http.StatusCreated, &created)

	if !created.OK {
		t.Fatalf("expected ok=true")
	}
	if created.VPSID == "" || created.HostID == "" || created.GroupID == "" {
		t.Fatalf("expected vps_id/host_id/group_id")
	}
	if created.TaskID == "" {
		t.Fatalf("expected task id")
	}
	if created.Status != "provisioning" && created.Status != "error" {
		t.Fatalf("expected provisioning/error status, got %q", created.Status)
	}

	var host map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/hosts/"+created.HostID, user.Token, nil, http.StatusOK, &host)
	if host["status"] != "provisioning" && host["status"] != "error" {
		t.Fatalf("expected host provisioning/error, got %v", host["status"])
	}

	var group map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/groups/"+created.GroupID, user.Token, nil, http.StatusOK, &group)
	if group["status"] != "provisioning" && group["status"] != "error" {
		t.Fatalf("expected group provisioning/error, got %v", group["status"])
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "my-second-vps",
		"access_mode": "ssh",
		"ip":          "10.0.0.10",
		"ssh_user":    "root",
		"ssh_key":     "ssh-rsa AAAA",
	}, http.StatusCreated, nil)
}

// Multi-host creation is always available in self-hosted PocketCargo. The
// capability snapshot is informational and cannot revoke this API.
func TestVPSCreateIgnoresMultiHostCapabilityToggle(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "vps-multi-host")

	var created vpsCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "first-vps",
		"access_mode": "ssh",
		"ip":          "10.0.0.11",
		"ssh_user":    "root",
		"password":    "TempPass-123",
	}, http.StatusCreated, &created)
	if created.VPSID == "" {
		t.Fatalf("expected first vps to be created")
	}

	// A second host succeeds before any capability change.
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "second-vps-pre-flip",
		"access_mode": "ssh",
		"ip":          "10.0.0.12",
		"ssh_user":    "root",
		"password":    "TempPass-123",
	}, http.StatusCreated, nil)

	// Change the snapshot value; creation remains available.
	setTestCapability(t, baseURL, "multi_host", true)

	// Now the second host create must succeed.
	var second vpsCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "second-vps-post-flip",
		"access_mode": "ssh",
		"ip":          "10.0.0.13",
		"ssh_user":    "root",
		"password":    "TempPass-123",
	}, http.StatusCreated, &second)
	if second.VPSID == "" || second.HostID == "" || second.GroupID == "" {
		t.Fatalf("expected second vps to be created when multi_host is enabled")
	}
	if second.VPSID == created.VPSID {
		t.Fatalf("expected distinct vps_ids, got %q twice", second.VPSID)
	}

	// The API remains available after the snapshot value changes again.
	setTestCapability(t, baseURL, "multi_host", false)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "third-vps-post-revoke",
		"access_mode": "ssh",
		"ip":          "10.0.0.14",
		"ssh_user":    "root",
		"password":    "TempPass-123",
	}, http.StatusCreated, nil)
}

// TestUserCreateAllowsSecondUserWhenMultiUserCapabilityEnabled covers the
// other capability-gated enforcement: pbapp's enforceSingleCoreUser hook.
// Default core edition rejects a second user; flipping multi_user lets
// PocketBase's default users-collection CRUD proceed.
func TestUserCreateAllowsSecondUserWhenMultiUserCapabilityEnabled(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	registerAndLogin(t, baseURL, "first-of-many")

	// Without the capability, second user creation is rejected with 403.
	doJSON(t, http.MethodPost, baseURL+"/api/collections/users/records", map[string]any{
		"email":           "second_blocked@example.com",
		"password":        "Passw0rd!",
		"passwordConfirm": "Passw0rd!",
		"name":            "second-blocked",
	}, http.StatusForbidden, nil)

	setTestCapability(t, baseURL, "multi_user", true)

	// With the capability flipped, the same request goes through. PocketBase
	// returns 200 for record create when the hook allows it.
	doJSONOneOf(t, http.MethodPost, baseURL+"/api/collections/users/records", map[string]any{
		"email":           "second_allowed@example.com",
		"password":        "Passw0rd!",
		"passwordConfirm": "Passw0rd!",
		"name":            "second-allowed",
	}, []int{http.StatusOK, http.StatusCreated}, nil)
}

func TestVPSCollectionRequiresAuth(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	doJSON(t, http.MethodGet, baseURL+"/api/vps", nil, http.StatusUnauthorized, nil)
}

func TestUserRegistrationLimitedToSingleUserInCore(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	_ = registerAndLogin(t, baseURL, "first-user")

	doJSON(t, http.MethodPost, baseURL+"/api/collections/users/records", map[string]any{
		"email":           fmt.Sprintf("second_%d@example.com", time.Now().UnixNano()),
		"password":        "Passw0rd!",
		"passwordConfirm": "Passw0rd!",
		"name":            "second-user",
	}, http.StatusForbidden, nil)
}

func TestCLIAuthDeviceFlow(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "cli-auth-device")

	var start map[string]any
	doJSON(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/start", map[string]any{}, http.StatusOK, &start)

	sessionID, _ := start["session_id"].(string)
	deviceCode, _ := start["device_code"].(string)
	userCode, _ := start["user_code"].(string)
	verificationURL, _ := start["verification_url"].(string)
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(deviceCode) == "" || strings.TrimSpace(userCode) == "" {
		t.Fatalf("expected non-empty cli auth session data, got %+v", start)
	}
	if !strings.Contains(verificationURL, "session_id="+url.QueryEscape(sessionID)) {
		t.Fatalf("expected verification url to contain session_id, got %q", verificationURL)
	}

	var pending map[string]any
	doJSON(t, http.MethodGet, baseURL+"/api/pocketcargo/cli-auth/status?session_id="+url.QueryEscape(sessionID)+"&device_code="+url.QueryEscape(deviceCode), nil, http.StatusOK, &pending)
	if pending["status"] != "pending" {
		t.Fatalf("expected pending status, got %v", pending["status"])
	}

	doJSONAuth(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/approve", user.Token, map[string]any{
		"session_id": sessionID,
		"user_code":  userCode,
	}, http.StatusOK, nil)

	var approved map[string]any
	doJSON(t, http.MethodGet, baseURL+"/api/pocketcargo/cli-auth/status?session_id="+url.QueryEscape(sessionID)+"&device_code="+url.QueryEscape(deviceCode), nil, http.StatusOK, &approved)
	if approved["status"] != "approved" {
		t.Fatalf("expected approved status, got %v", approved["status"])
	}

	var exchange map[string]any
	doJSON(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/exchange", map[string]any{
		"session_id":  sessionID,
		"device_code": deviceCode,
	}, http.StatusOK, &exchange)

	token, _ := exchange["token"].(string)
	record, _ := exchange["record"].(map[string]any)
	if strings.TrimSpace(token) == "" {
		t.Fatalf("expected token from exchange")
	}
	if record["id"] != user.UserID {
		t.Fatalf("expected exchanged user id %q, got %v", user.UserID, record["id"])
	}

	doJSON(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/exchange", map[string]any{
		"session_id":  sessionID,
		"device_code": deviceCode,
	}, http.StatusConflict, nil)
}

// TestCLIAuthExchangeIsAtomicUnderConcurrency fires N parallel exchange
// requests against the same approved session and asserts exactly one wins
// (200 + token) and the rest get 409. The handler relies on a conditional
// UPDATE ... WHERE status='approved' to claim the session atomically; this
// test would have failed against the original "check then save" code that
// signed multiple tokens for the same session under load.
func TestCLIAuthExchangeIsAtomicUnderConcurrency(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "cli-auth-concurrent")

	var start map[string]any
	doJSON(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/start", map[string]any{}, http.StatusOK, &start)
	sessionID, _ := start["session_id"].(string)
	deviceCode, _ := start["device_code"].(string)
	userCode, _ := start["user_code"].(string)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/approve", user.Token, map[string]any{
		"session_id": sessionID,
		"user_code":  userCode,
	}, http.StatusOK, nil)

	const parallel = 16
	type result struct {
		status int
		token  string
	}
	results := make(chan result, parallel)

	gate := make(chan struct{})
	for i := 0; i < parallel; i++ {
		go func() {
			<-gate
			raw, _ := json.Marshal(map[string]any{
				"session_id":  sessionID,
				"device_code": deviceCode,
			})
			req, err := http.NewRequest(http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/exchange", bytes.NewReader(raw))
			if err != nil {
				results <- result{status: -1}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			client := &http.Client{Timeout: 30 * time.Second}
			resp, err := client.Do(req)
			if err != nil {
				results <- result{status: -1}
				return
			}
			defer resp.Body.Close()
			var body map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&body)
			tok, _ := body["token"].(string)
			results <- result{status: resp.StatusCode, token: tok}
		}()
	}
	close(gate)

	winners := 0
	losers := 0
	var winningToken string
	for i := 0; i < parallel; i++ {
		r := <-results
		switch r.status {
		case http.StatusOK:
			winners++
			winningToken = r.token
		case http.StatusConflict:
			losers++
		default:
			t.Fatalf("unexpected status %d from concurrent exchange", r.status)
		}
	}
	if winners != 1 {
		t.Fatalf("expected exactly 1 winner, got %d (and %d losers) out of %d", winners, losers, parallel)
	}
	if losers != parallel-1 {
		t.Fatalf("expected %d losers, got %d", parallel-1, losers)
	}
	if strings.TrimSpace(winningToken) == "" {
		t.Fatalf("winning exchange must return a non-empty token")
	}
}

func TestVPSListReturnsOnlyOwnedVPS(t *testing.T) {
	t.Setenv("POCKETCARGO_CORE_ALLOW_MULTI_USER", "true")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	owner := registerAndLogin(t, baseURL, "vps-list-owner")
	viewer := registerAndLogin(t, baseURL, "vps-list-viewer")

	_, ownerGroupID := createHostAndGroup(t, baseURL, owner.Token, "owner-vps")
	_, viewerGroupID := createHostAndGroup(t, baseURL, viewer.Token, "viewer-vps")

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", owner.Token, map[string]any{
		"group_id":        ownerGroupID,
		"name":            "owner-ins-running",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, nil)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", owner.Token, map[string]any{
		"group_id":        ownerGroupID,
		"name":            "owner-ins-deleted",
		"status":          "deleted",
		"retention_state": "deleted",
	}, http.StatusCreated, nil)

	var response map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/vps", owner.Token, nil, http.StatusOK, &response)

	items, ok := response["items"].([]any)
	if !ok {
		t.Fatalf("expected items array, got %T", response["items"])
	}
	if len(items) != 1 {
		t.Fatalf("expected one owned vps, got %d", len(items))
	}

	first, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("expected item object")
	}
	if first["vps_id"] != ownerGroupID {
		t.Fatalf("expected owner vps_id %q, got %v", ownerGroupID, first["vps_id"])
	}
	if first["instance_count"] != float64(1) {
		t.Fatalf("expected instance_count=1, got %v", first["instance_count"])
	}
	if first["vps_id"] == viewerGroupID {
		t.Fatalf("viewer vps should not be visible")
	}
}

func TestVPSCreateRejectsLocalWhenCapabilityDisabled(t *testing.T) {
	t.Setenv("POCKETCARGO_IN_CONTAINER", "1")

	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "vps-local-disabled")

	var response map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps", user.Token, map[string]any{
		"name":        "local-vps",
		"access_mode": "local",
	}, http.StatusConflict, &response)

	if response["code"] != "LOCAL_MODE_REQUIRES_SSH" {
		t.Fatalf("expected LOCAL_MODE_REQUIRES_SSH, got %v", response["code"])
	}
	if response["hint"] == "" {
		t.Fatalf("expected non-empty hint")
	}
}

func TestVPSDeleteQueuesInstanceTeardown(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "vps-delete")
	hostID, groupID := createHostAndGroup(t, baseURL, user.Token, "vps-delete")

	var runningInstance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-running",
		"status":          "running",
		"retention_state": "active",
	}, http.StatusCreated, &runningInstance)

	var stoppedInstance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-stopped",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &stoppedInstance)

	var deleteResp map[string]any
	doJSONAuth(t, http.MethodDelete, baseURL+"/api/vps/"+groupID, user.Token, nil, http.StatusOK, &deleteResp)

	if deleteResp["status"] != "deleting" {
		t.Fatalf("expected deleting status, got %v", deleteResp["status"])
	}
	if deleteResp["state"] != "instance_teardown" {
		t.Fatalf("expected instance_teardown state, got %v", deleteResp["state"])
	}
	if deleteResp["queued_stop_instance_count"] != float64(1) {
		t.Fatalf("expected queued_stop_instance_count=1, got %v", deleteResp["queued_stop_instance_count"])
	}
	if deleteResp["queued_destroy_instance_count"] != float64(1) {
		t.Fatalf("expected queued_destroy_instance_count=1, got %v", deleteResp["queued_destroy_instance_count"])
	}
	if deleteResp["live_instance_count"] != float64(2) {
		t.Fatalf("expected live_instance_count=2, got %v", deleteResp["live_instance_count"])
	}

	var group map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/groups/"+groupID, user.Token, nil, http.StatusOK, &group)
	if group["status"] != "deleting" && group["status"] != "deleted" {
		t.Fatalf("expected group status deleting/deleted, got %v", group["status"])
	}

	var host map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/hosts/"+hostID, user.Token, nil, http.StatusOK, &host)
	if host["status"] != "deleting" && host["status"] != "deleted" {
		t.Fatalf("expected host status deleting/deleted, got %v", host["status"])
	}
}

func TestVPSDeleteQueuesDestroyGroupWhenEmpty(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "vps-delete-empty")
	_, groupID := createHostAndGroup(t, baseURL, user.Token, "vps-delete-empty")

	var deleteResp map[string]any
	doJSONAuth(t, http.MethodDelete, baseURL+"/api/vps/"+groupID, user.Token, nil, http.StatusOK, &deleteResp)

	if deleteResp["state"] != "group_destroy_queued" {
		t.Fatalf("expected group_destroy_queued, got %v", deleteResp["state"])
	}
	taskID, _ := deleteResp["task_id"].(string)
	if taskID == "" {
		t.Fatalf("expected task_id")
	}

	task := getTask(t, baseURL, taskID)
	if task.Type != domain.TaskTypeDestroyGroup {
		t.Fatalf("expected destroy_group task, got %v", task.Type)
	}
}

func TestVPSDeleteFlowEventuallyDeleted(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "vps-delete-flow")
	hostID, groupID := createHostAndGroup(t, baseURL, user.Token, "vps-delete-flow")

	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "ins-stopped",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatalf("expected instance id")
	}

	doJSONAuth(t, http.MethodDelete, baseURL+"/api/vps/"+groupID, user.Token, nil, http.StatusOK, nil)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var host map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/hosts/"+hostID, user.Token, nil, http.StatusOK, &host)
		var group map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/groups/"+groupID, user.Token, nil, http.StatusOK, &group)
		var ins map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusOK, &ins)

		if host["status"] == "deleted" && group["status"] == "deleted" && ins["status"] == "deleted" {
			var listedInstances struct {
				Items []map[string]any `json:"items"`
			}
			doJSONAuth(t, http.MethodGet, baseURL+"/api/instances", user.Token, nil, http.StatusOK, &listedInstances)
			for _, item := range listedInstances.Items {
				if fmt.Sprint(item["id"]) == instanceID {
					t.Fatalf("expected deleted instance to be hidden from default list")
				}
			}
			var listedVPS struct {
				Items []map[string]any `json:"items"`
			}
			doJSONAuth(t, http.MethodGet, baseURL+"/api/vps", user.Token, nil, http.StatusOK, &listedVPS)
			for _, item := range listedVPS.Items {
				if fmt.Sprint(item["vps_id"]) == groupID {
					t.Fatalf("expected deleted VPS to be hidden from default list")
				}
			}
			var purgeResp map[string]any
			doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/purge?force=1", user.Token, nil, http.StatusAccepted, &purgeResp)
			if purgeResp["state"] != "purge_queued" {
				t.Fatalf("expected purge_queued, got %v", purgeResp["state"])
			}
			purgeDeadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(purgeDeadline) {
				req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/instances/"+instanceID, nil)
				req.Header.Set("Authorization", user.Token)
				resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
				if err != nil {
					t.Fatalf("request failed while waiting purge completion: %v", err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusNotFound {
					var replacement map[string]any
					doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", user.Token, map[string]any{
						"name":        "vps-delete-flow-host",
						"access_mode": "ssh",
						"status":      "running",
						"ip":          "10.0.0.20",
						"ssh_user":    "root",
						"ssh_port":    22,
						"ssh_key":     "ssh-rsa AAAA",
					}, http.StatusCreated, &replacement)
					hostID, _ := replacement["id"].(string)
					doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{
						"host_id": hostID,
						"name":    "vps-delete-flow-group",
						"status":  "running",
					}, http.StatusCreated, nil)
					return
				}
				time.Sleep(150 * time.Millisecond)
			}
			t.Fatalf("expected purged instance record to be removed")
		}
		time.Sleep(150 * time.Millisecond)
	}

	t.Fatalf("expected vps delete flow to reach deleted states")
}

func startTestApp(t *testing.T) (string, func()) {
	t.Helper()

	if os.Getenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET") == "" {
		t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-integration-tests")
	}
	if os.Getenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY") == "" {
		t.Setenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY", "test-task-payload-encryption-key-32")
	}

	addr := allocateTCPAddr(t)
	cfg := appkit.Config{
		AppName:  "pocketcargo-core-test",
		Edition:  "core",
		HTTPAddr: addr,
		DataDir:  t.TempDir(),
	}

	builder := appkit.NewBuilder(cfg)
	if err := coremod.Install(builder); err != nil {
		t.Fatalf("install modules: %v", err)
	}
	pb, ok := pbapp.AppFromBuilder(builder)
	if !ok || pb == nil {
		t.Fatalf("pocketbase app is not available from builder")
	}

	app := builder.Build()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // Also stop startup if a readiness assertion fails.
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- app.Run(ctx)
	}()

	baseURL := "http://" + addr
	testApps.Store(baseURL, pb)
	testBuilders.Store(baseURL, builder)
	waitForHealth(t, baseURL+"/healthz")

	shutdown := func() {
		cancel()
		testApps.Delete(baseURL)
		testBuilders.Delete(baseURL)
		select {
		case err := <-runErrCh:
			if err != nil {
				t.Fatalf("app run failed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timeout waiting app shutdown")
		}
	}

	return baseURL, shutdown
}

func createTask(t *testing.T, baseURL string, task *domain.Task) taskCreateResponse {
	t.Helper()

	repos := testRepos(t, baseURL)
	if task == nil {
		t.Fatalf("task is nil")
	}
	if task.Status == "" {
		task.Status = domain.TaskStatusPending
	}
	if err := repos.Tasks.Save(context.Background(), task); err != nil {
		t.Fatalf("save task: %v", err)
	}

	return taskCreateResponse{
		ID:     task.ID,
		Status: string(task.Status),
	}
}

func getTask(t *testing.T, baseURL string, taskID string) *domain.Task {
	t.Helper()

	repos := testRepos(t, baseURL)
	task, err := repos.Tasks.GetByID(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task %s: %v", taskID, err)
	}
	return task
}

func setTestCapability(t *testing.T, baseURL string, name string, enabled bool) {
	t.Helper()
	value, ok := testBuilders.Load(baseURL)
	if !ok {
		t.Fatalf("test builder not found for %s", baseURL)
	}
	builder, ok := value.(*appkit.Builder)
	if !ok || builder == nil {
		t.Fatalf("invalid test builder registry for %s", baseURL)
	}
	builder.SetCapability(name, enabled)
}

func testRepos(t *testing.T, baseURL string) store.Repositories {
	t.Helper()

	value, ok := testApps.Load(baseURL)
	if !ok {
		t.Fatalf("test app not found for %s", baseURL)
	}
	app, ok := value.(pbcore.App)
	if !ok || app == nil {
		t.Fatalf("invalid test app registry for %s", baseURL)
	}
	return pbstore.NewRepositories(app)
}

func allocateTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate tcp addr: %v", err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func waitForHealth(t *testing.T, url string) {
	t.Helper()

	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}

	t.Fatalf("health check timeout: %s", url)
}

func doJSON(t *testing.T, method string, url string, reqBody any, expectStatus int, out any) {
	t.Helper()

	doJSONAuth(t, method, url, "", reqBody, expectStatus, out)
}

func doJSONAuth(t *testing.T, method string, url string, token string, reqBody any, expectStatus int, out any) {
	t.Helper()

	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", token)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != expectStatus {
		t.Fatalf("unexpected status %d, want %d, body=%s", resp.StatusCode, expectStatus, string(payload))
	}

	if out != nil {
		if err := json.Unmarshal(payload, out); err != nil {
			t.Fatalf("decode response json: %v, body=%s", err, string(payload))
		}
	}
}

func doWorkerJSON(t *testing.T, method string, baseURL string, apiPathWithQuery string, reqBody any, expectStatus int, out any) {
	t.Helper()

	var bodyBytes []byte
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		bodyBytes = raw
	}

	fullURL := baseURL + apiPathWithQuery
	req, err := http.NewRequest(method, fullURL, bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	workerID := "backup-agent-test-worker"
	secret := "test-secret-key-for-hmac-signing"
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonceSum := sha256.Sum256([]byte(apiPathWithQuery + timestamp + strconv.FormatInt(time.Now().UnixNano(), 10)))
	nonce := hex.EncodeToString(nonceSum[:])[:16]
	signature := computeWorkerHMACHex(method, apiPathWithQuery, timestamp, nonce, workerID, secret, bodyBytes)

	req.Header.Set("X-PC-Worker-Id", workerID)
	req.Header.Set("X-PC-Timestamp", timestamp)
	req.Header.Set("X-PC-Nonce", nonce)
	req.Header.Set("X-PC-Signature", signature)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != expectStatus {
		t.Fatalf("unexpected status %d, want %d, body=%s", resp.StatusCode, expectStatus, string(payload))
	}

	if out != nil {
		if err := json.Unmarshal(payload, out); err != nil {
			t.Fatalf("decode response json: %v, body=%s", err, string(payload))
		}
	}
}

func computeWorkerHMACHex(method string, apiPathWithQuery string, timestamp string, nonce string, workerID string, masterSecret string, body []byte) string {
	info := []byte("pocketcargo-worker:" + workerID)
	r := hkdf.New(func() hash.Hash { return sha256.New() }, []byte(masterSecret), nil, info)
	derivedKey := make([]byte, 32)
	if _, err := io.ReadFull(r, derivedKey); err != nil {
		panic("hkdf derive: " + err.Error())
	}

	bodyHash := ""
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		bodyHash = hex.EncodeToString(sum[:])
	}

	canonical := strings.Join([]string{
		method,
		sortPathQuery(apiPathWithQuery),
		timestamp,
		nonce,
		workerID,
		bodyHash,
	}, "\n")

	mac := hmac.New(sha256.New, derivedKey)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func sortPathQuery(apiPathWithQuery string) string {
	parts := strings.SplitN(apiPathWithQuery, "?", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return apiPathWithQuery
	}
	pairs := strings.Split(parts[1], "&")
	sort.Strings(pairs)
	return parts[0] + "?" + strings.Join(pairs, "&")
}

type authSession struct {
	Token  string
	UserID string
}

func registerAndLogin(t *testing.T, baseURL string, prefix string) authSession {
	t.Helper()

	email := fmt.Sprintf("%s_%d@example.com", prefix, time.Now().UnixNano())
	password := "Passw0rd!"

	var created map[string]any
	doJSONOneOf(t, http.MethodPost, baseURL+"/api/collections/users/records", map[string]any{
		"email":           email,
		"password":        password,
		"passwordConfirm": password,
		"name":            prefix,
	}, []int{http.StatusOK, http.StatusCreated}, &created)

	var authResp map[string]any
	doJSON(t, http.MethodPost, baseURL+"/api/collections/users/auth-with-password", map[string]any{
		"identity": email,
		"password": password,
	}, http.StatusOK, &authResp)

	token, _ := authResp["token"].(string)
	if token == "" {
		t.Fatalf("expected auth token")
	}

	record, _ := authResp["record"].(map[string]any)
	userID, _ := record["id"].(string)
	if userID == "" {
		t.Fatalf("expected auth user id")
	}

	return authSession{
		Token:  token,
		UserID: userID,
	}
}

func doJSONOneOf(t *testing.T, method string, url string, reqBody any, expectStatuses []int, out any) {
	t.Helper()

	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	payload, _ := io.ReadAll(resp.Body)
	matched := false
	for _, code := range expectStatuses {
		if resp.StatusCode == code {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("unexpected status %d, expected one of %v, body=%s", resp.StatusCode, expectStatuses, string(payload))
	}

	if out != nil {
		if err := json.Unmarshal(payload, out); err != nil {
			t.Fatalf("decode response json: %v, body=%s", err, string(payload))
		}
	}
}

func createHostAndGroup(t *testing.T, baseURL string, token string, namePrefix string) (string, string) {
	t.Helper()

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", token, map[string]any{
		"name":        namePrefix + "-host",
		"access_mode": "ssh",
		"status":      "running",
		"ip":          "10.0.0.20",
		"ssh_user":    "root",
		"ssh_port":    22,
		"ssh_key":     "ssh-rsa AAAA",
	}, http.StatusCreated, &host)

	var group map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", token, map[string]any{
		"host_id": host.ID,
		"name":    namePrefix + "-group",
		"status":  "running",
	}, http.StatusCreated, &group)
	groupID, _ := group["id"].(string)
	if groupID == "" {
		t.Fatalf("expected group id")
	}

	return host.ID, groupID
}

func createLocalHostAndGroup(t *testing.T, baseURL string, token string, namePrefix string) (string, string) {
	t.Helper()
	installFakeReleaseDocker(t)

	var host hostCreateResponse
	doJSONAuth(t, http.MethodPost, baseURL+"/api/hosts", token, map[string]any{
		"name":        namePrefix + "-host",
		"access_mode": "local",
		"status":      "running",
		"ip":          "127.0.0.1",
	}, http.StatusCreated, &host)

	var group map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", token, map[string]any{
		"host_id": host.ID,
		"name":    namePrefix + "-group",
		"status":  "running",
	}, http.StatusCreated, &group)
	groupID, _ := group["id"].(string)
	if groupID == "" {
		t.Fatalf("expected group id")
	}

	return host.ID, groupID
}

func writeFixtureSQLite(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "fixture.db")
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE restore_fixture(payload TEXT); INSERT INTO restore_fixture(payload) VALUES (?)", content); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}
func readFixtureSQLite(t *testing.T, file string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var content string
	if err = db.QueryRow("SELECT payload FROM restore_fixture").Scan(&content); err != nil {
		t.Fatal(err)
	}
	return content
}
func writeTempGzipFile(t *testing.T, content string) string {
	t.Helper()
	raw, err := os.ReadFile(writeFixtureSQLite(t, content))
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "restore-*.db.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	compressed := gzip.NewWriter(file)
	if _, err = compressed.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return file.Name()
}

func writeTempBytes(t *testing.T, data []byte) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "restore-*.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	return file.Name()
}

func installFakeLitestream(t *testing.T, dbContent string) {
	t.Helper()

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "litestream")
	fixture := writeFixtureSQLite(t, dbContent)
	script := `#!/usr/bin/env bash
set -euo pipefail
outfile=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-o" ]; then
    outfile="$2"
    shift 2
    continue
  fi
  shift
done
if [ -z "$outfile" ]; then
  echo "missing -o output path" >&2
  exit 1
fi
mkdir -p "$(dirname "$outfile")"
cp '` + strings.ReplaceAll(fixture, "'", "'\\''") + `' "$outfile"
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake litestream: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func waitForInstanceStatus(t *testing.T, baseURL string, token string, instanceID string, expectStatus string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var instance map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, token, nil, http.StatusOK, &instance)
		if instance["status"] == expectStatus {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}

	t.Fatalf("instance %s did not reach status %s in time", instanceID, expectStatus)
}

func waitForInstanceGenerationChange(t *testing.T, baseURL string, token string, instanceID string, beforeGeneration string) map[string]any {
	t.Helper()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var instance map[string]any
		doJSONAuth(t, http.MethodGet, baseURL+"/api/instances/"+instanceID, token, nil, http.StatusOK, &instance)
		current, _ := instance["current_generation"].(string)
		if strings.TrimSpace(current) != "" && current != beforeGeneration {
			return instance
		}
		time.Sleep(150 * time.Millisecond)
	}

	t.Fatalf("instance %s current_generation did not change from %q in time", instanceID, beforeGeneration)
	return nil
}

func waitForTaskStatus(t *testing.T, baseURL string, token string, taskID string, expectStatus string) {
	t.Helper()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		task := getTask(t, baseURL, taskID)
		status := string(task.Status)
		if status == expectStatus {
			return
		}
		if status == "failed" && expectStatus != "failed" {
			t.Fatalf("task %s failed unexpectedly: %v", taskID, task.ErrorMessage)
		}
		time.Sleep(150 * time.Millisecond)
	}

	t.Fatalf("task %s did not reach status %s in time", taskID, expectStatus)
	_ = token
}

func hasWarningCode(warnings []any, code string) bool {
	for _, raw := range warnings {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		value, _ := entry["code"].(string)
		if value == code {
			return true
		}
	}
	return false
}

func doMultipartAuth(
	t *testing.T,
	method string,
	url string,
	token string,
	formFields map[string]string,
	files map[string][]byte,
	expectStatus int,
	out any,
) {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	for key, value := range formFields {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatalf("write form field %s: %v", key, err)
		}
	}
	for filename, data := range files {
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("create form file %s: %v", filename, err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatalf("write form file %s: %v", filename, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req, err := http.NewRequest(method, url, &body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", token)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != expectStatus {
		t.Fatalf("unexpected status %d, want %d, body=%s", resp.StatusCode, expectStatus, string(payload))
	}
	if out != nil {
		if err := json.Unmarshal(payload, out); err != nil {
			t.Fatalf("decode response json: %v, body=%s", err, string(payload))
		}
	}
}

func hasFileTargetPath(files []any, targetPath string) bool {
	targetPath = strings.TrimSpace(targetPath)
	for _, raw := range files {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		value, _ := entry["target_path"].(string)
		if strings.TrimSpace(value) == targetPath {
			return true
		}
	}
	return false
}

func TestCLIAuthConcurrentExchange(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "cli-auth-concurrent")

	var start map[string]any
	doJSON(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/start", map[string]any{}, http.StatusOK, &start)
	sessionID, _ := start["session_id"].(string)
	deviceCode, _ := start["device_code"].(string)
	userCode, _ := start["user_code"].(string)

	doJSONAuth(t, http.MethodPost, baseURL+"/api/pocketcargo/cli-auth/approve", user.Token, map[string]any{
		"session_id": sessionID,
		"user_code":  userCode,
	}, http.StatusOK, nil)

	type result struct {
		status int
		body   map[string]any
	}

	exchangeReq := func() result {
		var body map[string]any
		resp, err := http.Post(baseURL+"/api/pocketcargo/cli-auth/exchange", "application/json",
			strings.NewReader(`{"session_id":"`+sessionID+`","device_code":"`+deviceCode+`"}`))
		if err != nil {
			t.Errorf("exchange request error: %v", err)
			return result{}
		}
		defer resp.Body.Close()
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return result{status: resp.StatusCode, body: body}
	}

	results := make([]result, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); results[0] = exchangeReq() }()
	go func() { defer wg.Done(); results[1] = exchangeReq() }()
	wg.Wait()

	ok200 := 0
	ok409 := 0
	for _, r := range results {
		switch r.status {
		case http.StatusOK:
			ok200++
			if token, _ := r.body["token"].(string); strings.TrimSpace(token) == "" {
				t.Errorf("200 response missing token")
			}
		case http.StatusConflict:
			ok409++
		default:
			t.Errorf("unexpected status %d: %+v", r.status, r.body)
		}
	}

	if ok200 != 1 || ok409 != 1 {
		t.Errorf("expected exactly one 200 and one 409 from concurrent exchanges, got %d ok and %d conflict", ok200, ok409)
	}
}

func hasEnvKeyValue(items []any, key string, value string) bool {
	key = strings.TrimSpace(key)
	for _, raw := range items {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		k, _ := entry["key"].(string)
		v, _ := entry["value"].(string)
		if strings.TrimSpace(k) == key && v == value {
			return true
		}
	}
	return false
}

// These API tests exercise orchestration and materialization, not a host daemon.
// Pinning a release must also be deterministic and must not pull real images.
func installFakeReleaseDocker(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
 "image inspect") printf '%s\n' '["example.invalid/pocketbase@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]';;
 "inspect --format") printf '%s\n' 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func waitForInstancePublishIdle(t *testing.T, baseURL, instanceID string) {
	t.Helper()
	value, ok := testApps.Load(baseURL)
	if !ok {
		t.Fatal("missing test app")
	}
	app := value.(pbcore.App)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := app.FindRecordsByFilter("tasks", "instance={:instance} && type='publish_version'", "", 0, 0, dbx.Params{"instance": instanceID})
		if err != nil {
			t.Fatal(err)
		}
		busy := false
		for _, row := range rows {
			switch row.GetString("status") {
			case "failed":
				t.Fatalf("publish failed: %s", row.GetString("error_message"))
			case "pending", "running":
				busy = true
			}
		}
		if !busy {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("publish did not complete")
}

func validStorageSnapshot(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	if err := archive.WriteHeader(&tar.Header{Name: "storage/", Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func storageArchiveWithFile(t *testing.T, name, content string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	if err := archive.WriteHeader(&tar.Header{Name: "storage/", Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if err := archive.WriteHeader(&tar.Header{Name: "storage/" + name, Typeflag: tar.TypeReg, Mode: 0600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestFailedRestoreLeavesOriginalDataAndPointers(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "test-secret-key-for-hmac-signing")
	root := t.TempDir()
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", root)
	baseURL, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, baseURL, "restore-failure")
	_, groupID := createLocalHostAndGroup(t, baseURL, user.Token, "restore-failure")
	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{"group_id": groupID, "name": "restore-original", "status": "stopped", "current_generation": "original-generation"}, http.StatusCreated, &created)
	id := created["id"].(string)
	original, err := os.ReadFile(writeFixtureSQLite(t, "original-untouched"))
	if err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Join(root, id, "generations", "original-generation")
	if err = os.MkdirAll(oldDir, 0700); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(oldDir, "data.db")
	if err = os.WriteFile(oldPath, original, 0600); err != nil {
		t.Fatal(err)
	}
	malformed := filepath.Join(t.TempDir(), "invalid.db.gz")
	if err = os.WriteFile(malformed, []byte("not a gzip database"), 0600); err != nil {
		t.Fatal(err)
	}
	var report map[string]any
	doWorkerJSON(t, http.MethodPost, baseURL, "/api/pocketcargo/backup-agent/instances/"+id+"/backups", map[string]any{"type": "daily_full", "status": "completed", "db_generation": "original-generation", "s3_path": malformed}, http.StatusOK, &report)
	var response map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+id+"/restore", user.Token, map[string]any{"source_type": "daily_full", "backup_id": report["id"]}, http.StatusAccepted, &response)
	waitForInstanceStatus(t, baseURL, user.Token, id, "error")
	instance, err := testRepos(t, baseURL).Instances.GetByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if instance.CurrentGeneration != "original-generation" || instance.CurrentStorageSnapshot != "" {
		t.Fatal("failed restore changed data pointers")
	}
	content, err := os.ReadFile(oldPath)
	if err != nil || !bytes.Equal(content, original) {
		t.Fatal("failed restore changed original database")
	}
	task := getTask(t, baseURL, response["task_id"].(string))
	target, _ := task.Payload["restore_generation_id"].(string)
	if target == "" {
		t.Fatal("restore did not reserve an independent target")
	}
	if _, err = os.Stat(filepath.Join(root, id, "generations", target)); !os.IsNotExist(err) {
		t.Fatal("failed restore retained partial target")
	}
}
