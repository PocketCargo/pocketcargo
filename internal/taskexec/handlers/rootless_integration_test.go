//go:build linux

package handlers

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"al.essio.dev/pkg/shellescape"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec"
)

// Opt-in: run only in the prepared isolated ordinary account with dedicated test
// images. It never uses the control database, S3, sudo or other host containers.
func TestRootlessMappedInstanceRelease(t *testing.T) {
	if os.Getenv("PC_ROOTLESS_P2_TEST") != "1" {
		t.Skip("isolated rootless integration environment required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	host := &domain.Host{AccessMode: domain.AccessModeLocal}
	report, err := hostruntime.Probe(ctx, host)
	if err != nil || !report.RuntimeAvailable {
		t.Fatalf("rootless prerequisites: %v", err)
	}
	root := t.TempDir()
	report.Profile.InstanceRoot = filepath.Join(root, "instances")
	report.Profile.ConfigRoot = filepath.Join(root, "config")
	report.Profile.StateRoot = filepath.Join(root, "state")
	report.Profile.ToolsImage = os.Getenv("PC_ROOTLESS_TEST_TOOLS")
	host.RuntimeProfile = report.Profile
	for _, key := range []string{"PC_ROOTLESS_TEST_APP", "PC_ROOTLESS_TEST_APP2", "PC_ROOTLESS_TEST_TOOLS"} {
		if os.Getenv(key) == "" {
			t.Fatalf("missing %s", key)
		}
	}
	op, err := hostfs.ForHost(host)
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := dataio.New(host)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := hostruntime.New(host)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := instanceexec.NewForHost(host)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	id := "p2-" + security.RandomString(10)
	input := instanceexec.OperationInput{InstanceID: id, ContainerID: "pc-" + id + "-v1", HostPort: port, Image: os.Getenv("PC_ROOTLESS_TEST_APP"), CurrentVersionID: "v1", CurrentGeneration: "g1", CurrentStorageSnapshot: "s1"}
	containers := []string{}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		for _, name := range containers {
			_ = executor.Destroy(cleanupCtx, instanceexec.OperationInput{InstanceID: id, ContainerID: name})
		}
		_ = op.RunCommand(cleanupCtx, "rm -rf "+shellescape.Quote(op.Layout().ForInstance(id).InstanceRoot))
	}()
	writeEnv := func(version string) {
		t.Helper()
		if err := op.WriteFile(ctx, op.Layout().VersionEnvFile(id, version), []byte("P2_FIXTURE=only-test-data\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	healthy := func() {
		t.Helper()
		client := &http.Client{Timeout: time.Second}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
			if err == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusOK {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("application did not become healthy")
	}
	appSQL := func(container, sql string) string {
		t.Helper()
		result, err := runner.Docker(ctx, "exec", container, "sqlite3", "/pb_data/data.db", sql)
		if err != nil {
			t.Fatalf("application UID cannot access its database: %v", err)
		}
		return strings.TrimSpace(string(result.Stdout))
	}
	pair := func(g, s string) releaseDataPair {
		gen := pbcore.NewRecord(pbcore.NewBaseCollection("db_generations"))
		gen.Id = g
		snap := pbcore.NewRecord(pbcore.NewBaseCollection("storage_snapshots"))
		snap.Id = s
		return releaseDataPair{gen, snap}
	}
	fileState := func(db, attachment string) string {
		t.Helper()
		result, err := mapped.Run(ctx, `set -eu; sha256sum "$1" "$2"; stat -c '%u:%g:%a' "$1" "$2"; sqlite3 "file:$1?mode=ro&immutable=1" 'select count(*) from p2_evidence;'`, nil, db, attachment)
		if err != nil {
			t.Fatalf("mapped read failed: %v", err)
		}
		return string(result.Stdout)
	}
	writeEnv("v1")
	containers = append(containers, input.ContainerID)
	if err = executor.Start(ctx, input); err != nil {
		t.Fatal(err)
	}
	healthy()
	paths := op.Layout().ForPointers(id, "v1", "g1", "s1")
	if err = op.WriteFile(ctx, filepath.Join(paths.StorageDir, "private.txt"), []byte("frozen-attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = op.RunCommand(ctx, "chmod 700 "+shellescape.Quote(paths.DataDir)+" "+shellescape.Quote(paths.StorageDir)+"; chown 1000:1000 "+shellescape.Quote(filepath.Join(paths.StorageDir, "private.txt"))); err != nil {
		t.Fatal(err)
	}
	appSQL(input.ContainerID, "CREATE TABLE p2_evidence(id INTEGER PRIMARY KEY, payload TEXT); INSERT INTO p2_evidence VALUES(1,'original');")
	if err = op.RunCommand(ctx, "chmod 600 "+shellescape.Quote(paths.DBPath)); err != nil {
		t.Fatal(err)
	}
	if _, err = os.ReadFile(paths.DBPath); !os.IsPermission(err) {
		t.Fatalf("ordinary host account unexpectedly read mapped private DB: %v", err)
	}
	// Reusing a matching container must work; changed layout/image must be refused.
	if err = executor.Start(ctx, input); err != nil {
		t.Fatal(err)
	}
	mismatched := input
	mismatched.CurrentGeneration = "wrong-generation"
	if err = executor.Start(ctx, mismatched); err == nil {
		t.Fatal("reused a container with different data mounts")
	}
	if err = executor.Stop(ctx, input); err != nil {
		t.Fatal(err)
	}
	checkpoint := pair("checkpoint-generation", "checkpoint-snapshot")
	if err = copyReleaseData(ctx, op, id, paths, checkpoint, true); err != nil {
		t.Fatal(err)
	}
	frozen := op.Layout().ForPointers(id, "v1", checkpoint.generation.Id, checkpoint.snapshot.Id)
	before := fileState(frozen.DBPath, filepath.Join(frozen.StorageDir, "private.txt"))
	if !strings.Contains(before, "1000:1000:600") {
		t.Fatal("checkpoint did not preserve private file ownership/mode")
	}
	t.Log("PASS mapped private UID1000 data and frozen checkpoint")
	working := pair("working-generation", "working-snapshot")
	if err = copyReleaseData(ctx, op, id, frozen, working, true); err != nil {
		t.Fatal(err)
	}
	input.ContainerID = "pc-" + id + "-v2"
	input.CurrentVersionID = "v2"
	input.CurrentGeneration = working.generation.Id
	input.CurrentStorageSnapshot = working.snapshot.Id
	input.Image = os.Getenv("PC_ROOTLESS_TEST_APP2")
	writeEnv("v2")
	containers = append(containers, input.ContainerID)
	if err = executor.Start(ctx, input); err != nil {
		t.Fatal(err)
	}
	healthy()
	appSQL(input.ContainerID, "INSERT INTO p2_evidence VALUES(2,'upgraded');")
	if count := appSQL(input.ContainerID, "SELECT count(*) FROM p2_evidence;"); count != "2" {
		t.Fatalf("upgraded DB has %s rows", count)
	}
	if after := fileState(frozen.DBPath, filepath.Join(frozen.StorageDir, "private.txt")); after != before {
		t.Fatal("upgrade changed frozen checkpoint")
	}
	t.Log("PASS UID2000 working copy is writable; frozen UID1000 checkpoint unchanged")
	if err = executor.Stop(ctx, input); err != nil {
		t.Fatal(err)
	}
	rollback := pair("rollback-generation", "rollback-snapshot")
	if err = copyReleaseData(ctx, op, id, frozen, rollback, true); err != nil {
		t.Fatal(err)
	}
	input.ContainerID = "pc-" + id + "-rollback"
	input.CurrentVersionID = "v1"
	input.CurrentGeneration = rollback.generation.Id
	input.CurrentStorageSnapshot = rollback.snapshot.Id
	input.Image = os.Getenv("PC_ROOTLESS_TEST_APP")
	containers = append(containers, input.ContainerID)
	if err = executor.Start(ctx, input); err != nil {
		t.Fatal(err)
	}
	healthy()
	if count := appSQL(input.ContainerID, "SELECT count(*) FROM p2_evidence;"); count != "1" {
		t.Fatalf("rollback DB has %s rows", count)
	}
	if err = executor.Restart(ctx, input); err != nil {
		t.Fatal(err)
	}
	healthy()
	logs, err := executor.Logs(ctx, instanceexec.LogsInput{ContainerID: input.ContainerID, Tail: 5})
	if err != nil || logs == "" {
		t.Fatalf("instance logs unavailable: %v", err)
	}
	if after := fileState(frozen.DBPath, filepath.Join(frozen.StorageDir, "private.txt")); after != before {
		t.Fatal("rollback changed frozen checkpoint")
	}
	t.Log("PASS UID1000 rollback, restart, logs and checkpoint preservation")
	if err = executor.Destroy(ctx, input); err != nil {
		t.Fatal(err)
	}
	if err = executor.Destroy(ctx, input); err != nil {
		t.Fatal("destroy retry is not idempotent:", err)
	}
	t.Log("PASS idempotent container destruction")
	helperCtx, helperCancel := context.WithTimeout(ctx, 2*time.Second)
	_, helperErr := mapped.Run(helperCtx, "sleep 60", nil)
	helperCancel()
	if helperErr == nil {
		t.Fatal("cancelled helper reported success")
	}
	helpers, err := runner.Docker(ctx, "ps", "--filter", "label=pc.data_root="+op.Layout().Root, "--format", "{{.Names}}")
	if err != nil || strings.TrimSpace(string(helpers.Stdout)) != "" {
		t.Fatalf("cancelled helper remained running: %v", err)
	}
	t.Log("PASS cancelled mapped operation removes its helper container")

}
