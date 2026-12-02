//go:build linux

package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	aws "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/objectstorage"
)

type callbackStatus struct {
	http.ResponseWriter
	status int
}

func (w *callbackStatus) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// This opt-in suite runs the actual control plane, task executor, container agent,
// HMAC routes and a dedicated real-S3 prefix. It must run in the prepared VPS account.
func TestRootlessAgentBackupRestore(t *testing.T) {
	if os.Getenv("PC_ROOTLESS_AGENT_TEST") != "1" {
		t.Skip("dedicated Linux rootless/S3 environment required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	for _, key := range []string{"PC_ROOTLESS_TEST_TOOLS", "PC_ROOTLESS_TEST_APP", "PC_ROOTLESS_CALLBACK_HOST", "POCKETCARGO_BACKUP_STORAGE_BUCKET", "POCKETCARGO_BACKUP_STORAGE_ACCESS_KEY", "POCKETCARGO_BACKUP_STORAGE_SECRET_KEY"} {
		if os.Getenv(key) == "" {
			t.Fatalf("missing %s", key)
		}
	}
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", security.RandomString(48))
	t.Setenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY", security.RandomString(48))
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "false")
	t.Setenv("POCKETCARGO_INSTANCE_IMAGE", os.Getenv("PC_ROOTLESS_TEST_APP"))
	prefix := "pocketcargo-p0/p3-" + strings.ToLower(security.RandomString(20))
	t.Setenv("POCKETCARGO_BACKUP_STORAGE_OBJECT_PREFIX", prefix)
	baseURL, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, baseURL, "rootless-p3")
	upstream, _ := url.Parse(baseURL)
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	var reports atomic.Int64
	callback, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	callbackServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/pocketcargo/backup-agent/") {
			http.NotFound(w, r)
			return
		}
		status := &callbackStatus{ResponseWriter: w}
		proxy.ServeHTTP(status, r)
		if status.status == http.StatusOK && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/backups") {
			reports.Add(1)
		}
	})}
	go callbackServer.Serve(callback)
	defer callbackServer.Close()
	callbackURL := "http://" + net.JoinHostPort(os.Getenv("PC_ROOTLESS_CALLBACK_HOST"), fmt.Sprint(callback.Addr().(*net.TCPAddr).Port))
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", callbackURL)
	cfg := corecfg.LoadBackupRuntime()
	s3cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Storage.Region), awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.Storage.AccessKey, cfg.Storage.SecretKey, "")))
	if err != nil {
		t.Fatal(err)
	}
	client := s3.NewFromConfig(s3cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(cfg.Storage.Endpoint)
		o.UsePathStyle = cfg.Storage.ForcePathStyle
	})
	report, err := hostruntime.Probe(ctx, &domain.Host{AccessMode: domain.AccessModeLocal})
	if err != nil || !report.RuntimeAvailable {
		t.Fatalf("runtime probe: %v", err)
	}
	root := t.TempDir()
	report.Profile.InstanceRoot = filepath.Join(root, "instances")
	report.Profile.ConfigRoot = filepath.Join(root, "config")
	report.Profile.StateRoot = filepath.Join(root, "state")
	report.Profile.ToolsImage = os.Getenv("PC_ROOTLESS_TEST_TOOLS")
	repos := testRepos(t, baseURL)
	host := &domain.Host{Name: "p3-fixture", UserID: user.UserID, AccessMode: domain.AccessModeLocal, Status: domain.HostStatusRunning, RuntimeProfile: report.Profile}
	if err = repos.Hosts.Save(ctx, host); err != nil {
		t.Fatal(err)
	}
	runner, err := hostruntime.New(host)
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := dataio.New(host)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := instanceruntime.LayoutForHost(host)
	if err != nil {
		t.Fatal(err)
	}
	instanceID := ""
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		agents, _ := runner.Docker(cleanup, "ps", "--all", "--filter", "label=pc.host_id="+host.ID, "--format", "{{.Names}}")
		for _, name := range strings.Fields(string(agents.Stdout)) {
			_, _ = runner.Docker(cleanup, "stop", "--time", "20", name)
			_, _ = runner.Docker(cleanup, "rm", "--force", name)
		}
		if instanceID != "" {
			containers, _ := runner.Docker(cleanup, "ps", "--all", "--filter", "label=pc.instance_id="+instanceID, "--format", "{{.Names}}")
			for _, name := range strings.Fields(string(containers.Stdout)) {
				_, _ = runner.Docker(cleanup, "rm", "--force", name)
			}
			_, _ = mapped.Run(cleanup, `rm -rf -- "$1"`, nil, layout.ForInstance(instanceID).InstanceRoot)
		}
		clearRootlessTestPrefix(t, cleanup, client, cfg.Storage.Bucket, prefix)
	}()
	if err = agentexec.Install(ctx, host, cfg); err != nil {
		t.Fatal("install agent:", err)
	}
	if err = agentexec.Install(ctx, host, cfg); err != nil {
		t.Fatal("idempotent install:", err)
	}
	if info, err := os.Stat(filepath.Join(report.Profile.ConfigRoot, "config.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("agent configuration is not private")
	}
	t.Log("PASS ordinary-user agent install, idempotent reuse and configuration acknowledgement")
	var group map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/groups", user.Token, map[string]any{"host_id": host.ID, "name": "p3-group", "status": "running"}, http.StatusCreated, &group)
	var created map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{"group_id": group["id"], "name": "p3-app", "status": "stopped", "container_id": "pc-p3-" + strings.ToLower(security.RandomString(12))}, http.StatusCreated, &created)
	instanceID = created["id"].(string)
	appValue, _ := testApps.Load(baseURL)
	app := appValue.(pbcore.App)
	genCol, _ := app.FindCollectionByNameOrId("db_generations")
	generation := pbcore.NewRecord(genCol)
	generation.Set("instance", instanceID)
	generation.Set("generation_no", 1)
	generation.Set("source", "initial")
	generation.Set("status", "active")
	if err = app.Save(generation); err != nil {
		t.Fatal(err)
	}
	generation.Set("bucket", cfg.Storage.Bucket)
	generation.Set("object_prefix", prefix+"/instances/"+instanceID+"/"+generation.Id)
	if err = app.Save(generation); err != nil {
		t.Fatal(err)
	}
	snapshotCol, _ := app.FindCollectionByNameOrId("storage_snapshots")
	snapshot := pbcore.NewRecord(snapshotCol)
	for k, v := range map[string]any{"instance": instanceID, "snapshot_no": 1, "source": "initial", "status": "active", "bucket": "local", "storage_provider": "local", "object_prefix": "fixture"} {
		snapshot.Set(k, v)
	}
	if err = app.Save(snapshot); err != nil {
		t.Fatal(err)
	}
	instance, err := repos.Instances.GetByID(ctx, instanceID)
	if err != nil {
		t.Fatal(err)
	}
	instance.CurrentGeneration = generation.Id
	instance.CurrentStorageSnapshot = snapshot.Id
	if err = repos.Instances.Save(ctx, instance); err != nil {
		t.Fatal(err)
	}
	waitTask := func(id string) {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			task := getTask(t, baseURL, id)
			if task.Status == domain.TaskStatusSucceeded {
				return
			}
			if task.Status == domain.TaskStatusFailed {
				t.Fatal("task failed:", task.ErrorMessage)
			}
			time.Sleep(100 * time.Millisecond)
		}
		task := getTask(t, baseURL, id)
		t.Fatalf("task timeout: %s", task.ErrorMessage)
	}
	action := func(tail string, body any) {
		t.Helper()
		var response map[string]any
		doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+tail, user.Token, body, http.StatusAccepted, &response)
		waitTask(response["task_id"].(string))
	}
	refresh := func() {
		t.Helper()
		var err error
		instance, err = repos.Instances.GetByID(ctx, instanceID)
		if err != nil {
			t.Fatal(err)
		}
	}
	healthy := func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		client := &http.Client{Timeout: time.Second}
		for time.Now().Before(deadline) {
			response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", instance.HostPort))
			if err == nil {
				response.Body.Close()
				if response.StatusCode == 200 {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("application is not healthy")
	}
	appSQL := func(sql string) string {
		t.Helper()
		result, err := runner.Docker(ctx, "exec", instance.ContainerID, "sqlite3", "/pb_data/data.db", sql)
		if err != nil {
			t.Fatal("application SQL:", err)
		}
		return strings.TrimSpace(string(result.Stdout))
	}
	action("/start", nil)
	refresh()
	healthy()
	appSQL("CREATE TABLE p3_evidence(id INTEGER PRIMARY KEY,payload TEXT); INSERT INTO p3_evidence VALUES(1,'original');")
	active := layout.ForPointers(instance.ID, "", instance.CurrentGeneration, instance.CurrentStorageSnapshot)
	if err = mapped.WriteFile(ctx, filepath.Join(active.StorageDir, "private.txt"), []byte("original-attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = mapped.Run(ctx, `chmod 700 "$1" "$2"; chmod 600 "$3"; chown 1000:1000 "$4"`, nil, active.DataDir, active.StorageDir, active.DBPath, filepath.Join(active.StorageDir, "private.txt")); err != nil {
		t.Fatal(err)
	}
	var manual map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instance-backups", user.Token, map[string]any{"instance_id": instanceID}, http.StatusAccepted, &manual)
	waitTask(manual["task_id"].(string))
	refresh()
	if instance.Status != domain.InstanceStatusRunning {
		t.Fatal("manual backup lost the running state")
	}
	backups, err := repos.Backups.ListByInstance(ctx, instanceID, 100)
	if err != nil || len(backups) == 0 {
		t.Fatal("no backup report received")
	}
	raw, err := objectstorage.ReadBytes(ctx, cfg.Storage, backups[0].StoragePath)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	database, err := io.ReadAll(compressed)
	compressed.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(database) < 16 || string(database[:16]) != "SQLite format 3\x00" {
		t.Fatal("remote daily backup is not SQLite")
	}
	t.Log("PASS API start, private UID1000 daily backup, real S3 GET and real HMAC report")
	action("/stop", map[string]any{"full_backup_on_stop": true})
	refresh()
	backups, err = repos.Backups.ListByInstance(ctx, instanceID, 100)
	if err != nil {
		t.Fatal(err)
	}
	var recovery *domain.Backup
	for _, backup := range backups {
		if backup.Meta["storage_s3_path"] != "" && backup.Meta["storage_s3_path"] != nil {
			recovery = backup
			break
		}
	}
	if recovery == nil {
		t.Fatal("final backup did not capture active snapshot storage")
	}
	if _, err = mapped.Run(ctx, `sqlite3 "$1" "INSERT INTO p3_evidence VALUES(2,'later');"; printf changed > "$2"`, nil, active.DBPath, filepath.Join(active.StorageDir, "private.txt")); err != nil {
		t.Fatal(err)
	}
	before, err := mapped.Run(ctx, `sha256sum "$1" "$2"`, nil, active.DBPath, filepath.Join(active.StorageDir, "private.txt"))
	if err != nil {
		t.Fatal(err)
	}
	action("/restore", map[string]any{"source_type": "daily_full", "backup_id": recovery.ID})
	refresh()
	if instance.CurrentGeneration == generation.Id || instance.CurrentStorageSnapshot == snapshot.Id {
		t.Fatal("restore did not create new data pointers")
	}
	after, err := mapped.Run(ctx, `sha256sum "$1" "$2"`, nil, active.DBPath, filepath.Join(active.StorageDir, "private.txt"))
	if err != nil || !bytes.Equal(before.Stdout, after.Stdout) {
		t.Fatal("restore modified original working data")
	}
	action("/start", nil)
	refresh()
	healthy()
	if rows := appSQL("SELECT count(*) FROM p3_evidence;"); rows != "1" {
		t.Fatal("daily restore has incorrect data:", rows)
	}
	current := layout.ForPointers(instance.ID, "", instance.CurrentGeneration, instance.CurrentStorageSnapshot)
	restored, err := mapped.Run(ctx, `cat "$1"`, nil, filepath.Join(current.StorageDir, "private.txt"))
	if err != nil || string(restored.Stdout) != "original-attachment" {
		t.Fatal("active storage snapshot was not restored")
	}
	t.Log("PASS API final backup and DB/storage restore to fresh pointers; original data unchanged")
	action("/stop", nil)
	refresh()
	var mode map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/backup-mode", user.Token, map[string]any{"backup_mode": "streaming"}, http.StatusOK, &mode)
	waitTask(mode["task_id"].(string))
	action("/start", nil)
	refresh()
	healthy()
	appSQL("INSERT INTO p3_evidence VALUES(3,'streamed');")
	streamSource := instance.CurrentGeneration
	// The configured Litestream sync interval is five seconds. Require successful
	// source-prefix replication by restoring through the actual task/API below.
	time.Sleep(12 * time.Second)
	action("/stop", nil)
	refresh()
	action("/restore", map[string]any{"source_type": "streaming", "source_generation_id": streamSource})
	refresh()
	action("/start", nil)
	refresh()
	healthy()
	if rows := appSQL("SELECT count(*) FROM p3_evidence;"); rows != "2" {
		t.Fatal("streaming restore has incorrect committed rows:", rows)
	}
	if reports.Load() < 2 {
		t.Fatal("backup callbacks did not pass the real HMAC API")
	}
	action("/stop", nil)
	t.Log("PASS API streaming pause/resume and real-S3 source-generation restore; HMAC verified")
}

func clearRootlessTestPrefix(t *testing.T, ctx context.Context, client *s3.Client, bucket, prefix string) {
	t.Helper()
	if !strings.HasPrefix(prefix, "pocketcargo-p0/p3-") || len(prefix) < 30 {
		t.Error("refusing unsafe S3 cleanup prefix")
		return
	}
	removed := 0
	for attempts := 0; attempts < 30; attempts++ {
		listed, err := client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), Prefix: aws.String(prefix + "/"), MaxKeys: aws.Int32(1000)})
		if err != nil {
			t.Error("list test object versions failed")
			return
		}
		objects := []s3types.ObjectIdentifier{}
		for _, version := range listed.Versions {
			objects = append(objects, s3types.ObjectIdentifier{Key: version.Key, VersionId: version.VersionId})
		}
		for _, marker := range listed.DeleteMarkers {
			objects = append(objects, s3types.ObjectIdentifier{Key: marker.Key, VersionId: marker.VersionId})
		}
		if len(objects) == 0 {
			current, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix + "/"), MaxKeys: aws.Int32(1)})
			if err != nil || len(current.Contents) != 0 {
				t.Error("test S3 prefix not empty")
				return
			}
			t.Logf("PASS dedicated S3 prefix cleaned: %d versions/markers removed; zero objects remain", removed)
			return
		}
		for _, object := range objects {
			if !strings.HasPrefix(aws.ToString(object.Key), prefix+"/") {
				t.Error("refusing out-of-prefix cleanup")
				return
			}
		}
		result, err := client.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: aws.String(bucket), Delete: &s3types.Delete{Objects: objects, Quiet: aws.Bool(true)}})
		if err != nil || len(result.Errors) > 0 {
			t.Error("delete scoped test versions failed")
			return
		}
		removed += len(objects)
	}
	t.Error("S3 test cleanup exceeded its bounded iteration limit")
}
