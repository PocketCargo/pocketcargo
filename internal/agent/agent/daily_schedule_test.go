package agent

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

type reviewLog struct {
	sync.Mutex
	lines string
}

func (l *reviewLog) Write(p []byte) (int, error) {
	l.Lock()
	defer l.Unlock()
	l.lines += string(p)
	return len(p), nil
}
func (l *reviewLog) attempts() int {
	l.Lock()
	defer l.Unlock()
	return strings.Count(l.lines, "daily_full backup failed")
}

func TestReloadKeepsDailyBackupDeadline(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "instances")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(config.InstanceConfig{InstanceID: "review", BackupMode: "daily_full", DBPath: filepath.Join(root, "absent.db"), FullBackupCron: "400ms"})
	if err := os.WriteFile(filepath.Join(dir, "review.json"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(config.GlobalConfig{WorkerID: "review", HMACSecret: "fixture-only", InstanceConfigDir: dir, StateDir: filepath.Join(root, "state"), LitestreamMode: "process"})
	file := filepath.Join(root, "global.json")
	if err := os.WriteFile(file, cfg, 0600); err != nil {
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
	for i := 0; i < 8; i++ {
		if err := a.reload(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if logger.attempts() == 0 {
		t.Fatal("unchanged reloads postponed the backup deadline")
	}
	deadline := time.Now().Add(time.Second)
	for logger.attempts() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if logger.attempts() == 0 {
		t.Fatal("control interval did not attempt a backup")
	}

}

func TestDailyDeadlineSurvivesRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "daily", "next.json")
	original := time.Now().Add(-time.Hour).UTC()
	first, err := loadDailyDeadline(file, original)
	if err != nil {
		t.Fatal(err)
	}
	afterRestart, err := loadDailyDeadline(file, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !first.Equal(afterRestart) || !afterRestart.Equal(original) {
		t.Fatal("restart postponed an overdue backup")
	}
}
