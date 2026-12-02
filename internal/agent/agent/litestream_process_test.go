package agent

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

func TestStreamingProcessLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sqlite3"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "litestream"), []byte(`#!/bin/sh
printf '%s\n' "$$" >> "$STREAM_TEST_STARTS"
trap 'exit 0' TERM
while :; do sleep 0.02; done
`), 0700); err != nil {
		t.Fatal(err)
	}
	starts := filepath.Join(dir, "starts")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("STREAM_TEST_STARTS", starts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := New("", log.New(io.Discard, "", 0))
	a.runCtx = ctx
	defer a.stopStreamingProcesses()
	runtimeCfg := config.RuntimeConfig{LitestreamMode: "process", StateDir: filepath.Join(dir, "state"), Storage: config.StorageConfig{Bucket: "test", ObjectPrefix: "test", AccessKey: "first"}}
	if err := os.WriteFile(filepath.Join(dir, "data.db"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	instances := []config.InstanceConfig{{InstanceID: "one", BackupMode: "streaming", DBPath: filepath.Join(dir, "data.db"), Litestream: config.LitestreamConfig{Enabled: true}}}
	count := func() int { raw, _ := os.ReadFile(starts); return len(strings.Fields(string(raw))) }
	waitFor := func(expected int) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if count() == expected {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected %d starts, got %d", expected, count())
	}
	if err := a.reconcileStreamingProcesses(instances, runtimeCfg); err != nil {
		t.Fatal(err)
	}
	waitFor(1)
	first := a.streams["one"]
	if err := a.reconcileStreamingProcesses(instances, runtimeCfg); err != nil {
		t.Fatal(err)
	}
	if a.streams["one"] != first {
		t.Fatal("unchanged heartbeat restarted streaming")
	}
	runtimeCfg.Storage.AccessKey = "second"
	if err := a.reconcileStreamingProcesses(instances, runtimeCfg); err != nil {
		t.Fatal(err)
	}
	waitFor(2)
	select {
	case <-first.done:
	default:
		t.Fatal("old process still running after credential change")
	}
	current := a.streams["one"]
	// Invalid desired config must leave the current healthy process in place.
	invalid := append([]config.InstanceConfig(nil), instances...)
	invalid[0].RuntimeUser = "root"
	if err := a.reconcileStreamingProcesses(invalid, runtimeCfg); err == nil {
		t.Fatal("accepted runtime_user in process mode")
	}
	if a.streams["one"] != current {
		t.Fatal("invalid config replaced process")
	}
	if err := os.WriteFile(filepath.Join(dir, "sqlite3"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runtimeCfg.Storage.Region = "changed-region"
	if err := a.reconcileStreamingProcesses(instances, runtimeCfg); err == nil {
		t.Fatal("accepted failed database preparation")
	}
	if a.streams["one"] != current {
		t.Fatal("failed preparation stopped healthy process")
	}
	if err := os.WriteFile(filepath.Join(dir, "sqlite3"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runtimeCfg.Storage.Region = ""
	if err := a.reconcileStreamingProcesses(nil, runtimeCfg); err != nil {
		t.Fatal(err)
	}
	select {
	case <-current.done:
	default:
		t.Fatal("removed instance process still running")
	}
	if len(a.streams) != 0 {
		t.Fatal("removed process retained")
	}
	if err := a.reconcileStreamingProcesses(instances, runtimeCfg); err != nil {
		t.Fatal(err)
	}
	waitFor(3)
	current = a.streams["one"]
	cancel()
	select {
	case <-current.done:
	case <-time.After(5 * time.Second):
		t.Fatal("agent cancellation did not stop child")
	}
}

func TestStreamEnvironmentDoesNotInheritAWSCredentials(t *testing.T) {
	t.Setenv("AWS_PROFILE", "unrelated")
	t.Setenv("AWS_SESSION_TOKEN", "unrelated")
	t.Setenv("AWS_ENDPOINT_URL", "http://unrelated")
	env := streamEnvironment(config.StorageConfig{AccessKey: "dedicated", SecretKey: "private", Region: "test"})
	joined := strings.Join(env, "\n")
	for _, key := range []string{"AWS_PROFILE=", "AWS_SESSION_TOKEN=", "AWS_ENDPOINT_URL="} {
		if strings.Contains(joined, key) {
			t.Fatalf("inherited %s", key)
		}
	}
	if !strings.Contains(joined, "AWS_ACCESS_KEY_ID=dedicated") {
		t.Fatal("missing effective credentials")
	}
}

func TestMissingStreamingDatabaseWaitsWithoutCreatingOne(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := New("", log.New(io.Discard, "", 0))
	a.runCtx = ctx
	database := filepath.Join(dir, "not-created.db")
	cfg := config.RuntimeConfig{LitestreamMode: "process", StateDir: dir}
	instance := config.InstanceConfig{InstanceID: "waiting", BackupMode: "streaming", DBPath: database, Litestream: config.LitestreamConfig{Enabled: true}}
	if err := a.reconcileStreamingProcesses([]config.InstanceConfig{instance}, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(database); !os.IsNotExist(err) {
		t.Fatal("agent created an application database")
	}
	if len(a.streams) != 0 {
		t.Fatal("started streaming before the app database existed")
	}
}

func TestLitestreamStateIsSeparatedByGenerationIdentity(t *testing.T) {
	runtime := config.RuntimeConfig{StateDir: t.TempDir()}
	first := config.InstanceConfig{InstanceID: "app", DBGenerationID: "generation-one", DBGenerationNo: 1}
	second := first
	second.DBGenerationID = "generation-two"
	if litestreamStateDir(runtime, first) == litestreamStateDir(runtime, second) {
		t.Fatal("different generations share Litestream metadata")
	}
}
