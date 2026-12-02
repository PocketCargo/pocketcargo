package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

type dailyWorker struct {
	signature [32]byte
	cancel    context.CancelFunc
	done      chan struct{}
}

func (a *Agent) reconcileDailyFullLoops(ctx context.Context, cfg config.RuntimeConfig, instances []config.InstanceConfig) {
	a.dailyMu.Lock()
	defer a.dailyMu.Unlock()
	if a.daily == nil {
		a.daily = map[string]*dailyWorker{}
	}
	desired := map[string]config.InstanceConfig{}
	signatures := map[string][32]byte{}
	for _, instance := range instances {
		if instance.BackupMode != "daily_full" {
			continue
		}
		// Pausing streaming / disk and migration settings do not restart backups.
		raw, _ := json.Marshal([]any{instance.DBPath, instance.DBGenerationID, instance.Storage, instance.FullBackupCron, instance.DailyFullRetentionCount, cfg.Storage, cfg.StateDir, cfg.AdminURL, cfg.WorkerID, cfg.HMACSecret})
		desired[instance.InstanceID] = instance
		signatures[instance.InstanceID] = sha256.Sum256(raw)
	}
	for id, worker := range a.daily {
		sig, ok := signatures[id]
		if ok && sig == worker.signature {
			select {
			case <-worker.done: // A failed initialization must be retried on reload.
			default:
				continue
			}
		}
		worker.cancel()
		<-worker.done
		delete(a.daily, id)
	}
	for id, instance := range desired {
		if _, ok := a.daily[id]; ok {
			continue
		}
		loop, cancel := context.WithCancel(ctx)
		worker := &dailyWorker{signatures[id], cancel, make(chan struct{})}
		a.daily[id] = worker
		go func(inst config.InstanceConfig) { defer close(worker.done); a.runDailyFullLoop(loop, inst) }(instance)
	}
}
func (a *Agent) stopDailyFullLoops() {
	a.dailyMu.Lock()
	defer a.dailyMu.Unlock()
	for _, worker := range a.daily {
		worker.cancel()
	}
	for id, worker := range a.daily {
		<-worker.done
		delete(a.daily, id)
	}
}
