package instancesapi

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/authctx"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	_ "github.com/pocketcargo/pocketcargo/internal/pbmigrations"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
	"github.com/pocketcargo/pocketcargo/internal/taskexec/handlers"
)

func mutationFixture(t *testing.T) (pbcore.App, service.Services, *domain.Host, *domain.Group, *domain.Instance) {
	t.Helper()
	t.Setenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY", "review-fixture-only-encryption-key")
	app := pocketbase.NewWithConfig(pocketbase.Config{DefaultDataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	services := service.NewServices(pbstore.NewRepositories(app), app)
	host := &domain.Host{UserID: "review-owner", Name: "fixture", AccessMode: domain.AccessModeLocal, Status: domain.HostStatusRunning}
	if err := services.Hosts.SaveHost(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	group := &domain.Group{UserID: host.UserID, HostID: host.ID, Name: "fixture", Status: domain.GroupStatusRunning}
	if err := services.Groups.SaveGroup(context.Background(), group); err != nil {
		t.Fatal(err)
	}
	instance := &domain.Instance{GroupID: group.ID, Name: "fixture", Status: domain.InstanceStatusStopped, RetentionState: domain.RetentionStateActive, ReleasePrepared: true}
	if err := services.Instances.SaveInstance(context.Background(), instance); err != nil {
		t.Fatal(err)
	}
	return app, services, host, group, instance
}

type interleavedBody struct {
	io.Reader
	before func()
}

func (b *interleavedBody) Read(p []byte) (int, error) {
	if b.before != nil {
		f := b.before
		b.before = nil
		f()
	}
	return b.Reader.Read(p)
}
func (*interleavedBody) Close() error { return nil }

// Deterministic interleavings and fault injection guard the follow-up fixes.
func TestMetadataCannotOverwriteCommittedRelease(t *testing.T) {
	for _, action := range []string{"rename", "cors", "backup-mode"} {
		t.Run(action, func(t *testing.T) {
			app, services, host, _, instance := mutationFixture(t)
			col, err := app.FindCollectionByNameOrId("instance_versions")
			if err != nil {
				t.Fatal(err)
			}
			version := pbcore.NewRecord(col)
			version.Set("instance", instance.ID)
			version.Set("version_no", 1)
			version.Set("status", "draft")
			if err := app.Save(version); err != nil {
				t.Fatal(err)
			}
			ctx := authctx.WithAuth(context.Background(), host.UserID, "users")
			payload := `{"name":"renamed"}`
			if action == "cors" {
				payload = `{"cors_origins":"https://example.invalid"}`
			}
			if action == "backup-mode" {
				payload = `{"backup_mode":"streaming"}`
			}
			body := &interleavedBody{Reader: strings.NewReader(payload), before: func() {
				observed, err := services.Instances.GetInstance(ctx, instance.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = commitContentRelease(ctx, app, observed, version.Id, false); err != nil {
					t.Fatal(err)
				}
			}}
			req := httptest.NewRequest("PATCH", "/api/instances/"+instance.ID, body).WithContext(ctx)
			result := httptest.NewRecorder()
			switch action {
			case "rename":
				handleUpdateInstance(ctx, result, req, func() (service.Services, error) { return services, nil }, instance.ID)
			case "cors":
				handleSetCORSAction(ctx, result, req, services, instance)
			case "backup-mode":
				handleSetBackupModeAction(ctx, result, req, services, instance)
			}

			if result.Code != 409 {
				t.Fatalf("update response %d %s", result.Code, result.Body.String())
			}
			fresh, err := services.Instances.GetInstance(ctx, instance.ID)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := app.FindRecordsByFilter("tasks", "instance={:id} && status='pending'", "", 0, 0, map[string]any{"id": instance.ID})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || fresh.CurrentVersionID != version.Id || fresh.Status != domain.InstanceStatusMigrating {
				t.Fatalf("release reservation overwritten: tasks=%d version=%s status=%s", len(rows), fresh.CurrentVersionID, fresh.Status)
			}
		})
	}
}

func TestPurgeAfterConfirmedProviderDeletion(t *testing.T) {
	app, services, host, group, instance := mutationFixture(t)
	ctx := context.Background()
	host.Status = domain.HostStatusDeleted
	host.Provider = "digitalocean"
	host.ProviderHostID = ""
	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		t.Fatal(err)
	}
	group.Status = domain.GroupStatusDeleted
	if err := services.Groups.SaveGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	instance.Status = domain.InstanceStatusDeleted
	instance.RetentionState = domain.RetentionStateDeleted
	if err := services.Instances.SaveInstance(ctx, instance); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "retained-backup.db")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	backup := &domain.Backup{UserID: host.UserID, InstanceID: instance.ID, Type: domain.BackupTypeDailyFull, Status: domain.BackupStatusCompleted, StoragePath: path}
	if err := services.Backups.SaveBackup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho 'provider machine no longer exists' >&2\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	err := handlers.NewPurgeInstanceHandler(services).Handle(ctx, &domain.Task{InstanceID: instance.ID, Payload: map[string]any{"force": true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("backup was not cleaned")
	}
	if _, err := app.FindRecordById("instances", instance.ID); err == nil {
		t.Fatal("instance metadata remains")
	}
}

func TestDestroyGroupTerminalStateIsAtomic(t *testing.T) {
	app, services, host, group, instance := mutationFixture(t)
	ctx := context.Background()
	instance.Status = domain.InstanceStatusDeleted
	instance.RetentionState = domain.RetentionStateDeleted
	if err := services.Instances.SaveInstance(ctx, instance); err != nil {
		t.Fatal(err)
	}
	fail := true
	app.OnRecordUpdate("hosts").BindFunc(func(e *pbcore.RecordEvent) error {
		if fail && e.Record.GetString("status") == "deleted" {
			fail = false
			return errors.New("fixture transient final save failure")
		}
		return e.Next()
	})
	handler := handlers.NewDestroyGroupHandler(services, nil)
	task := &domain.Task{GroupID: group.ID, HostID: host.ID}
	if err := handler.Handle(ctx, task); err == nil {
		t.Fatal("expected injected save failure")
	}
	afterFailure, err := services.Groups.GetGroup(ctx, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterFailure.Status == domain.GroupStatusDeleted {
		t.Fatal("partial terminal commit")
	}
	if err := handler.Handle(ctx, task); err != nil {
		t.Fatal(err)
	}
	fresh, err := services.Hosts.GetHost(ctx, host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Status != domain.HostStatusDeleted {
		t.Fatalf("host completion failed: %s", fresh.Status)
	}
}

func TestPurgeStillRequiresUnconfirmedHostCleanup(t *testing.T) {
	for _, state := range []string{"active-provider", "unconfirmed-provider", "detached"} {
		t.Run(state, func(t *testing.T) {
			app, services, host, _, instance := mutationFixture(t)
			ctx := context.Background()
			host.Provider = "digitalocean"
			host.Status = domain.HostStatusDeleted
			if state == "active-provider" {
				host.Status = domain.HostStatusRunning
			}
			if state == "unconfirmed-provider" {
				host.ProviderHostID = "still-present"
			}
			if state == "detached" {
				host.Provider = ""
			}
			if err := services.Hosts.SaveHost(ctx, host); err != nil {
				t.Fatal(err)
			}
			instance.Status = domain.InstanceStatusDeleted
			instance.RetentionState = domain.RetentionStateDeleted
			if err := services.Instances.SaveInstance(ctx, instance); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 91\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := handlers.NewPurgeInstanceHandler(services).Handle(ctx, &domain.Task{InstanceID: instance.ID, Payload: map[string]any{"force": true}}); err == nil {
				t.Fatal("unconfirmed host skipped cleanup")
			}
			if _, err := app.FindRecordById("instances", instance.ID); err != nil {
				t.Fatal("cleanup failure lost record")
			}
		})
	}
}

func TestBackupModeQueueFailureRollsBackChange(t *testing.T) {
	app, services, host, _, instance := mutationFixture(t)
	before := instance.BackupMode
	app.OnRecordCreate("tasks").BindFunc(func(e *pbcore.RecordEvent) error { return errors.New("fixture queue failure") })
	ctx := authctx.WithAuth(context.Background(), host.UserID, "users")
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"backup_mode":"streaming"}`)).WithContext(ctx)
	result := httptest.NewRecorder()
	handleSetBackupModeAction(ctx, result, req, services, instance)
	if result.Code != 409 {
		t.Fatalf("expected conflict, got %d %s", result.Code, result.Body.String())
	}
	fresh, err := services.Instances.GetInstance(ctx, instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.BackupMode != before {
		t.Fatal("failed enqueue left changed backup mode")
	}
}

func TestDestroyGroupRepairsPartialTerminalState(t *testing.T) {
	_, services, host, group, instance := mutationFixture(t)
	ctx := context.Background()
	instance.Status = domain.InstanceStatusDeleted
	instance.RetentionState = domain.RetentionStateDeleted
	if err := services.Instances.SaveInstance(ctx, instance); err != nil {
		t.Fatal(err)
	}
	group.Status = domain.GroupStatusDeleted
	host.Status = domain.HostStatusDeleting
	if err := services.Groups.SaveGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		t.Fatal(err)
	}
	if err := handlers.NewDestroyGroupHandler(services, nil).Handle(ctx, &domain.Task{GroupID: group.ID, HostID: host.ID}); err != nil {
		t.Fatal(err)
	}
	fresh, err := services.Hosts.GetHost(ctx, host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Status != domain.HostStatusDeleted {
		t.Fatal("host terminal state not repaired")
	}
}
