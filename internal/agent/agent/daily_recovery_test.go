package agent

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

func TestReloadRestartsFailedDailyWorker(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "instances")
	state := filepath.Join(root, "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(config.InstanceConfig{InstanceID: "review-dead", BackupMode: "daily_full", DBPath: filepath.Join(root, "absent.db"), FullBackupCron: "50ms"})
	if err := os.WriteFile(filepath.Join(dir, "review-dead.json"), doc, 0600); err != nil {
		t.Fatal(err)
	}
	global, _ := json.Marshal(config.GlobalConfig{WorkerID: "review", HMACSecret: "fixture-only", InstanceConfigDir: dir, StateDir: state, LitestreamMode: "process"})
	file := filepath.Join(root, "global.json")
	if err := os.WriteFile(file, global, 0600); err != nil {
		t.Fatal(err)
	}
	schedule := filepath.Join(state, "daily-full", "review-dead", "next.json")
	if err := os.MkdirAll(filepath.Dir(schedule), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(schedule, []byte("invalid fixture deadline"), 0600); err != nil {
		t.Fatal(err)
	}
	logger := &reviewLog{}
	a := New(file, log.New(logger, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.runCtx = ctx
	defer a.stopInstanceLoops()
	defer a.stopDailyFullLoops()
	defer a.stopStreamingProcesses()
	if err := a.reload(); err != nil {
		t.Fatal(err)
	}
	a.dailyMu.Lock()
	dead := a.daily["review-dead"]
	a.dailyMu.Unlock()
	select {
	case <-dead.done:
	case <-time.After(time.Second):
		t.Fatal("expected schedule load error to end worker")
	}
	if err := saveDailyDeadline(schedule, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.reload(); err != nil {
		t.Fatal(err)
	}
	a.dailyMu.Lock()
	after := a.daily["review-dead"]
	a.dailyMu.Unlock()
	if after == dead {
		t.Fatal("exited worker reused")
	}
	time.Sleep(200 * time.Millisecond)
	if logger.attempts() == 0 {
		t.Fatal("daily backup did not resume")
	}
}
