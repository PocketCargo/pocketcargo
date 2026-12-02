package instancesapi

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/authctx"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/taskexec/handlers"
)

func TestBackupBlocksPublishAndMetadata(t *testing.T) {
	app, services, host, group, instance := mutationFixture(t)
	ctx := context.Background()
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
	col, _ := app.FindCollectionByNameOrId("instance_versions")
	version := pbcore.NewRecord(col)
	version.Set("instance", instance.ID)
	version.Set("version_no", 1)
	version.Set("status", "draft")
	if err := app.Save(version); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{Type: domain.TaskTypeBackupManual, Status: domain.TaskStatusRunning, InstanceID: instance.ID, GroupID: group.ID, HostID: host.ID}
	if err := services.Tasks.SaveTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	interleaved := false
	app.OnRecordAfterCreateSuccess("backups").BindFunc(func(e *pbcore.RecordEvent) error {
		observed, err := services.Instances.GetInstance(ctx, instance.ID)
		if err != nil {
			return err
		}
		if _, err = commitContentRelease(ctx, app, observed, version.Id, false); err == nil {
			return errors.New("publish bypassed backup reservation")
		}
		auth := authctx.WithAuth(ctx, host.UserID, "users")
		req := httptest.NewRequest("PATCH", "/", strings.NewReader(`{"name":"renamed"}`)).WithContext(auth)
		w := httptest.NewRecorder()
		handleUpdateInstance(auth, w, req, func() (service.Services, error) { return services, nil }, instance.ID)
		if w.Code != 409 {
			return errors.New("metadata bypassed backup reservation")
		}
		interleaved = true
		return e.Next()
	})
	if err := handlers.NewBackupManualHandler(services).Handle(ctx, task); err != nil {
		t.Fatal(err)
	}
	fresh, _ := services.Instances.GetInstance(ctx, instance.ID)
	draft, _ := app.FindRecordById("instance_versions", version.Id)
	if !interleaved || fresh.CurrentVersionID != "" || fresh.Status != domain.InstanceStatusStopped || draft.GetString("status") != "draft" {
		t.Fatal("backup changed release state")
	}
}

func TestBackupOutcomeNeverOverwritesConcurrentState(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failure], func(t *testing.T) {
			app, services, host, group, instance := mutationFixture(t)
			ctx := context.Background()
			t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
			root := t.TempDir()
			if failure {
				root = filepath.Join(root, "blocked")
				if err := os.WriteFile(root, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("POCKETCARGO_BACKUP_ROOT", root)
			task := &domain.Task{Type: domain.TaskTypeBackupManual, Status: domain.TaskStatusRunning, InstanceID: instance.ID, GroupID: group.ID, HostID: host.ID}
			if err := services.Tasks.SaveTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			app.OnRecordAfterCreateSuccess("backups").BindFunc(func(e *pbcore.RecordEvent) error {
				row, err := app.FindRecordById("instances", instance.ID)
				if err != nil {
					return err
				}
				row.Set("name", "new-name")
				row.Set("cors_origins", "https://new.example")
				if failure {
					row.Set("current_version_id", "new-release")
					row.Set("status", "migrating")
					row.Set("last_error_message", "other operation")
				}
				if err = app.Save(row); err != nil {
					return err
				}
				return e.Next()
			})
			err := handlers.NewBackupManualHandler(services).Handle(ctx, task)
			if (err != nil) != failure {
				t.Fatalf("unexpected result %v", err)
			}
			fresh, _ := services.Instances.GetInstance(ctx, instance.ID)
			if fresh.Name != "new-name" || fresh.CORSOrigins != "https://new.example" {
				t.Fatal("concurrent metadata lost")
			}
			if failure && (fresh.CurrentVersionID != "new-release" || fresh.Status != domain.InstanceStatusMigrating || fresh.LastErrorMessage != "other operation") {
				t.Fatal("concurrent lifecycle overwritten")
			}
		})
	}
}

func TestBackupInitializationFailureRecordsFailedAttempt(t *testing.T) {
	_, services, host, group, instance := mutationFixture(t)
	ctx := context.Background()
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "false")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "")
	task := &domain.Task{Type: domain.TaskTypeBackupManual, Status: domain.TaskStatusRunning, InstanceID: instance.ID, GroupID: group.ID, HostID: host.ID}
	if err := services.Tasks.SaveTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := handlers.NewBackupManualHandler(services).Handle(ctx, task); err == nil {
		t.Fatal("missing agent configuration accepted")
	}
	backup, err := services.Backups.GetBackupByTaskID(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if backup.Type != domain.BackupTypeManual || backup.Status != domain.BackupStatusFailed || backup.ErrorMessage == "" {
		t.Fatal("failed initialization left a pending backup")
	}
}
