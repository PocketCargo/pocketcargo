package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
	"github.com/pocketcargo/pocketcargo/internal/taskexec/handlers"
)

type scopeProvider struct{ destroyed atomic.Int32 }

func (*scopeProvider) Name() string { return "digitalocean" }
func (*scopeProvider) Provision(context.Context, appkit.HostProvisionInput) (appkit.HostProvisionResult, error) {
	return appkit.HostProvisionResult{}, errors.New("unexpected provision")
}
func (p *scopeProvider) Destroy(context.Context, string, map[string]string) error {
	p.destroyed.Add(1)
	return nil
}
func TestGroupConstraintAndProviderDestructionScope(t *testing.T) {
	t.Setenv("POCKETCARGO_DIGITALOCEAN_TOKEN", "fixture-only")
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "scope-fix")
	hid, gid := createHostAndGroup(t, base, user.Token, "scope-fix")
	doJSONAuth(t, http.MethodPost, base+"/api/groups", user.Token, map[string]any{"host_id": hid, "name": "second", "status": "running"}, 400, nil)
	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	host, _ := app.FindRecordById("hosts", hid)
	host.Set("provider", "digitalocean")
	host.Set("provider_host_id", "fixture")
	if err := app.Save(host); err != nil {
		t.Fatal(err)
	}
	// Simulate anomalous historical data which the API now prevents creating.
	col, _ := app.FindCollectionByNameOrId("groups")
	other := pbcore.NewRecord(col)
	other.Set("user", user.UserID)
	other.Set("host", hid)
	other.Set("name", "historical-second")
	other.Set("status", "running")
	if err := app.Save(other); err != nil {
		t.Fatal(err)
	}
	value, _ = testBuilders.Load(base)
	builder := value.(*appkit.Builder)
	provider := &scopeProvider{}
	builder.RegisterHostProvisioner(provider)
	services := service.NewServices(pbstore.NewRepositories(app), app)
	err := handlers.NewDestroyGroupHandler(services, builder).Handle(context.Background(), &domain.Task{GroupID: gid, HostID: hid})
	if err == nil || !strings.Contains(err.Error(), "another active group") {
		t.Fatalf("wrong delete guard %v", err)
	}
	if provider.destroyed.Load() != 0 {
		t.Fatal("provider destroyed host with another group")
	}
}
func TestContentPublishRollsBackWhenTaskCannotBeQueued(t *testing.T) {
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "publish-atomic")
	_, gid := createLocalHostAndGroup(t, base, user.Token, "publish-atomic")
	var instance map[string]any
	doJSONAuth(t, http.MethodPost, base+"/api/instances", user.Token, map[string]any{"group_id": gid, "name": "publish-atomic", "status": "stopped"}, 201, &instance)
	iid := instance["id"].(string)
	var artifact map[string]any
	doMultipartAuth(t, http.MethodPost, base+"/api/instances/"+iid+"/artifacts", user.Token, map[string]string{"kind": "hook", "path": "pb_hooks/test.pb.js"}, map[string][]byte{"test.pb.js": []byte("// fixture")}, 200, &artifact)
	vid := artifact["version_id"].(string)
	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	app.OnRecordCreate("tasks").BindFunc(func(e *pbcore.RecordEvent) error {
		if e.Record.GetString("type") == "publish_version" {
			return errors.New("fixture queue failure")
		}
		return e.Next()
	})
	doJSONAuth(t, http.MethodPost, base+"/api/instances/"+iid+"/versions/"+vid+"/publish", user.Token, nil, http.StatusInternalServerError, nil)
	fresh, _ := app.FindRecordById("instances", iid)
	draft, _ := app.FindRecordById("instance_versions", vid)
	if fresh.GetString("current_version_id") != "" || fresh.GetString("status") != "stopped" || draft.GetString("status") != "draft" {
		t.Fatal("failed queue left a partial release commit")
	}
}
func TestPurgeRemovesRuntimeAndKeepsFailedCleanupMetadata(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("POCKETCARGO_INSTANCE_ROOT_DIR", root)
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "purge-cleanup")
	_, gid := createLocalHostAndGroup(t, base, user.Token, "purge-cleanup")
	var instance map[string]any
	doJSONAuth(t, http.MethodPost, base+"/api/instances", user.Token, map[string]any{"group_id": gid, "name": "purge-cleanup", "status": "stopped"}, 201, &instance)
	iid := instance["id"].(string)
	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	versions, _ := app.FindCollectionByNameOrId("instance_versions")
	version := pbcore.NewRecord(versions)
	version.Set("instance", iid)
	version.Set("version_no", 1)
	version.Set("status", "archived")
	if err := app.Save(version); err != nil {
		t.Fatal(err)
	}
	envs, _ := app.FindCollectionByNameOrId("version_envs")
	env := pbcore.NewRecord(envs)
	env.Set("version", version.Id)
	env.Set("env_key", "FIXTURE")
	env.Set("env_value", "test-value")
	if err := app.Save(env); err != nil {
		t.Fatal(err)
	}
	record, _ := app.FindRecordById("instances", iid)
	record.Set("status", "deleted")
	record.Set("retention_state", "deleted")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, iid, "versions", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("FIXTURE=value"), 0600); err != nil {
		t.Fatal(err)
	}
	services := service.NewServices(pbstore.NewRepositories(app), app)
	blocked := t.TempDir()
	os.WriteFile(filepath.Join(blocked, "file"), []byte("fixture"), 0600)
	backup := &domain.Backup{UserID: user.UserID, InstanceID: iid, Type: domain.BackupTypeDailyFull, Status: domain.BackupStatusCompleted, StoragePath: blocked}
	if err := services.Backups.SaveBackup(context.Background(), backup); err != nil {
		t.Fatal(err)
	}
	handler := handlers.NewPurgeInstanceHandler(services)
	task := &domain.Task{InstanceID: iid, Payload: map[string]any{"force": true}}
	if err := handler.Handle(context.Background(), task); err == nil {
		t.Fatal("backup cleanup failure was ignored")
	}
	if _, err := app.FindRecordById("instances", iid); err != nil {
		t.Fatal("lost metadata after failed cleanup")
	}
	if _, err := app.FindRecordById("version_envs", env.Id); err != nil {
		t.Fatal("lost child metadata before cleanup completed")
	}
	os.Remove(filepath.Join(blocked, "file"))
	if err := handler.Handle(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, iid)); !os.IsNotExist(err) {
		t.Fatal("purged runtime directory remains")
	}
	if _, err := app.FindRecordById("instances", iid); err == nil {
		t.Fatal("purged record remains")
	}
	for collection, id := range map[string]string{"instance_versions": version.Id, "version_envs": env.Id} {
		if _, err := app.FindRecordById(collection, id); err == nil {
			t.Fatalf("orphan %s remains", collection)
		}
	}

}
func TestGroupCreationRejectsDeletingHost(t *testing.T) {
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "deleting-host")
	hid, _ := createHostAndGroup(t, base, user.Token, "deleting-host")
	value, _ := testApps.Load(base)
	app := value.(pbcore.App)
	host, _ := app.FindRecordById("hosts", hid)
	host.Set("status", "deleting")
	if err := app.Save(host); err != nil {
		t.Fatal(err)
	}
	doJSONAuth(t, http.MethodPost, base+"/api/groups", user.Token, map[string]any{"host_id": hid, "name": "late-create"}, 400, nil)
}
