package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/agent/admin"
	agentpkg "github.com/pocketcargo/pocketcargo/internal/agent/agent"
	agentcfg "github.com/pocketcargo/pocketcargo/internal/agent/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

func TestAgentBackupIdentityAndRetention(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 required for backup integration")
	}
	base, shutdown := startTestApp(t)
	defer shutdown()
	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	services := service.NewServices(testRepos(t, base), app)
	ctx := context.Background()
	host := &domain.Host{UserID: "backup-fixture-owner", Name: "identity", AccessMode: domain.AccessModeLocal, Status: domain.HostStatusRunning}
	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		t.Fatal(err)
	}
	group := &domain.Group{UserID: host.UserID, HostID: host.ID, Name: "identity", Status: domain.GroupStatusRunning}
	if err := services.Groups.SaveGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	instance := &domain.Instance{GroupID: group.ID, Name: "identity", Status: domain.InstanceStatusStopped, RetentionState: domain.RetentionStateActive}
	if err := services.Instances.SaveInstance(ctx, instance); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	objects := map[string][]byte{}
	var deleted []string
	failNextPut := false
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "PUT":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			if failNextPut {
				failNextPut = false
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(400)
				io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>fixture rejected</Message></Error>`)
				return
			}
			objects[r.URL.Path] = body
			w.Header().Set("ETag", `"fixture"`)
			w.WriteHeader(200)
		case "DELETE":
			delete(objects, r.URL.Path)
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(204)
		default:
			w.WriteHeader(400)
		}
	}))
	defer s3.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "instances")
	os.Mkdir(dir, 0700)
	db := filepath.Join(root, "data.db")
	if out, err := exec.Command(sqlite, db, "CREATE TABLE fixture (value TEXT); INSERT INTO fixture VALUES ('backup-ok');").CombinedOutput(); err != nil {
		t.Fatalf("sqlite fixture: %v %s", err, out)
	}
	storage := agentcfg.StorageConfig{Bucket: "fixture", Endpoint: s3.URL, Region: "us-east-1", AccessKey: "fixture-access", SecretKey: "fixture-secret", ForcePathStyle: true, ObjectPrefix: "identity"}
	global := agentcfg.GlobalConfig{AdminURL: base, WorkerID: host.ID, HMACSecret: os.Getenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"), InstanceConfigDir: dir, StateDir: filepath.Join(root, "state"), LitestreamMode: "process", Storage: storage}
	instCfg := agentcfg.InstanceConfig{InstanceID: instance.ID, BackupMode: "daily_full", DBPath: db, DailyFullRetentionCount: 1}
	for name, doc := range map[string]any{filepath.Join(root, "global.json"): global, filepath.Join(dir, instance.ID+".json"): instCfg} {
		raw, _ := json.Marshal(doc)
		if err := os.WriteFile(name, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runner := agentpkg.New(filepath.Join(root, "global.json"), log.New(io.Discard, "", 0))
	client := admin.New(base, host.ID, global.HMACSecret)
	retained := []string{}
	var heldDailyTask *domain.Task
	var heldDailyBackup string
	for _, kind := range []domain.BackupType{domain.BackupTypeManual, domain.BackupTypeFinalOnStop, domain.BackupTypeDailyFull} {
		t.Run(string(kind), func(t *testing.T) {
			task := &domain.Task{Type: domain.TaskTypeBackupManual, Status: domain.TaskStatusRunning, InstanceID: instance.ID, GroupID: group.ID, HostID: host.ID}
			if err := services.Tasks.SaveTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			backup := &domain.Backup{UserID: host.UserID, InstanceID: instance.ID, TaskID: task.ID, Type: kind, Status: domain.BackupStatusPending}
			if err := services.Backups.SaveBackup(ctx, backup); err != nil {
				t.Fatal(err)
			}
			request := agentcfg.BackupRequest{BackupID: backup.ID, TaskID: task.ID, Type: string(kind)}
			if err := runner.RunDailyFullBackupOnce(ctx, instance.ID, request); err != nil {
				t.Fatal(err)
			}
			saved, err := services.Backups.GetBackup(ctx, backup.ID)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Type != kind || saved.TaskID != task.ID || saved.Status != domain.BackupStatusCompleted {
				t.Fatalf("identity lost: %#v", saved)
			}
			key := "/fixture/" + strings.TrimPrefix(saved.StoragePath, "s3://fixture/")
			mu.Lock()
			raw := append([]byte(nil), objects[key]...)
			mu.Unlock()
			gz, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(gz)
			gz.Close()
			if err != nil {
				t.Fatal(err)
			}
			restored := filepath.Join(root, backup.ID+".db")
			os.WriteFile(restored, body, 0600)
			if out, err := exec.Command(sqlite, restored, "SELECT value FROM fixture;").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "backup-ok" {
				t.Fatalf("unusable backup %v %s", err, out)
			}
			if kind == domain.BackupTypeFinalOnStop {
				saved.StorageSnapshotID = "fixture-snapshot"
				saved.Meta["attachment"] = "preserve"
				if err := services.Backups.SaveBackup(ctx, saved); err != nil {
					t.Fatal(err)
				}
			}
			report := admin.BackupReportRequest{BackupID: backup.ID, TaskID: task.ID, Type: string(kind), Status: "completed", S3Path: saved.StoragePath}
			if err := client.ReportBackup(ctx, instance.ID, report); err != nil {
				t.Fatal("duplicate report failed", err)
			}
			duplicate, _ := services.Backups.GetBackup(ctx, backup.ID)
			if kind == domain.BackupTypeFinalOnStop && (duplicate.StorageSnapshotID != "fixture-snapshot" || duplicate.Meta["attachment"] != "preserve") {
				t.Fatal("duplicate report erased attachment metadata")
			}
			badGeneration := report
			badGeneration.DBGeneration = "foreign-generation"
			if err := client.ReportBackup(ctx, instance.ID, badGeneration); err == nil {
				t.Fatal("generation mismatch accepted")
			}
			badType := report
			badType.Type = "manual"
			if kind == domain.BackupTypeManual {
				badType.Type = "final_on_stop"
			}
			if err := client.ReportBackup(ctx, instance.ID, badType); err == nil {
				t.Fatal("type mismatch accepted")
			}
			report.TaskID = "wrong-task"
			if err := client.ReportBackup(ctx, instance.ID, report); err == nil {
				t.Fatal("mismatched task accepted")
			}
			report.TaskID = task.ID
			report.S3Path += "-replacement"
			if err := client.ReportBackup(ctx, instance.ID, report); err == nil {
				t.Fatal("completed artifact replaced")
			}
			saved, _ = services.Backups.GetBackup(ctx, backup.ID)
			if saved.StoragePath == report.S3Path {
				t.Fatal("rejection changed saved object")
			}
			if kind == domain.BackupTypeDailyFull {
				heldDailyTask = task
				heldDailyBackup = backup.ID
			} else {
				task.Status = domain.TaskStatusSucceeded
				if err := services.Tasks.SaveTask(ctx, task); err != nil {
					t.Fatal(err)
				}
			}

			if kind != domain.BackupTypeDailyFull {
				retained = append(retained, backup.ID)
			}
		})
	}
	if err := runner.RunDailyFullBackupOnce(ctx, instance.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := services.Backups.GetBackup(ctx, heldDailyBackup); err != nil {
		t.Fatal("retention deleted an unacknowledged backup", err)
	}
	mu.Lock()
	earlyDeletes := len(deleted)
	mu.Unlock()
	if earlyDeletes != 0 {
		t.Fatal("active backup task was not held")
	}
	heldDailyTask.Status = domain.TaskStatusSucceeded
	if err := services.Tasks.SaveTask(ctx, heldDailyTask); err != nil {
		t.Fatal(err)
	}
	if err := runner.RunDailyFullBackupOnce(ctx, instance.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range retained {
		if _, err := services.Backups.GetBackup(ctx, id); err != nil {
			t.Fatal("daily retention removed requested backup", err)
		}
	}
	rows, err := client.ListBackups(ctx, instance.ID, map[string]string{"type": "manual"})
	if err != nil || len(rows.Items) != 1 {
		t.Fatalf("manual filter: %v %#v", err, rows)
	}
	mu.Lock()
	count := len(deleted)
	mu.Unlock()
	if count != 2 {
		t.Fatalf("expected only the two older daily objects pruned, got %d", count)
	}
	t.Run("failed upload retries same identity", func(t *testing.T) {
		task := &domain.Task{Type: domain.TaskTypeBackupManual, Status: domain.TaskStatusRunning, InstanceID: instance.ID, GroupID: group.ID, HostID: host.ID}
		if err := services.Tasks.SaveTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		backup := &domain.Backup{UserID: host.UserID, InstanceID: instance.ID, TaskID: task.ID, Type: domain.BackupTypeManual, Status: domain.BackupStatusPending}
		if err := services.Backups.SaveBackup(ctx, backup); err != nil {
			t.Fatal(err)
		}
		request := agentcfg.BackupRequest{BackupID: backup.ID, TaskID: task.ID, Type: "manual"}
		mu.Lock()
		failNextPut = true
		mu.Unlock()
		if err := runner.RunDailyFullBackupOnce(ctx, instance.ID, request); err == nil {
			t.Fatal("failed upload reported success")
		}
		failed, err := services.Backups.GetBackup(ctx, backup.ID)
		if err != nil {
			t.Fatal(err)
		}
		if failed.Type != domain.BackupTypeManual || failed.TaskID != task.ID || failed.Status != domain.BackupStatusFailed || failed.ErrorMessage == "" {
			t.Fatal("failed report lost identity")
		}
		if err := runner.RunDailyFullBackupOnce(ctx, instance.ID, request); err != nil {
			t.Fatal(err)
		}
		completed, err := services.Backups.GetBackup(ctx, backup.ID)
		if err != nil {
			t.Fatal(err)
		}
		if completed.Status != domain.BackupStatusCompleted || completed.TaskID != task.ID || completed.ErrorMessage != "" {
			t.Fatal("retry did not complete the same backup")
		}
	})

}
