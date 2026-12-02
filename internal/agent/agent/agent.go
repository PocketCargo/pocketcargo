package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/agent/admin"
	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

const version = "dev"

type Agent struct {
	streamMu   sync.Mutex
	streams    map[string]*streamProcess
	dailyMu    sync.Mutex
	daily      map[string]*dailyWorker
	configPath string
	logger     *log.Logger

	mu                 sync.RWMutex
	runtime            config.RuntimeConfig
	instances          []config.InstanceConfig
	client             *admin.Client
	runCtx             context.Context
	instanceLoopCancel context.CancelFunc
}

func New(configPath string, logger *log.Logger) *Agent {
	return &Agent{
		configPath: configPath,
		logger:     logger,
	}
}

func (a *Agent) Run(ctx context.Context, reloadCh <-chan os.Signal) error {
	defer a.stopInstanceLoops()
	defer a.stopStreamingProcesses()
	defer a.stopDailyFullLoops()
	a.mu.Lock()
	a.runCtx = ctx
	a.mu.Unlock()

	if err := a.reload(); err != nil {
		return err
	}

	ticker := time.NewTicker(a.heartbeatInterval())
	defer ticker.Stop()

	if err := a.sendHeartbeat(ctx); err != nil {
		a.logger.Printf("heartbeat failed: %v", err)
	}

	for {
		select {
		case <-ctx.Done():
			a.logger.Printf("shutdown requested")
			a.stopInstanceLoops()
			return nil
		case <-reloadCh:
			a.logger.Printf("received reload signal")
			if err := a.reload(); err != nil {
				a.logger.Printf("reload failed: %v", err)
				continue
			}
			ticker.Reset(a.heartbeatInterval())
		case <-ticker.C:
			if err := a.sendHeartbeat(ctx); err != nil {
				a.logger.Printf("heartbeat failed: %v", err)
			}
		}
	}
}

func (a *Agent) reload() error {
	previousRuntime, previousInstances, _ := a.snapshot()
	runtimeCfg, err := config.LoadGlobalConfig(a.configPath)
	if err != nil {
		return fmt.Errorf("load global config: %w", err)
	}
	if previousRuntime.LitestreamMode != "" && previousRuntime.LitestreamMode != runtimeCfg.LitestreamMode {
		return errors.New("changing litestream_mode requires restarting the agent")
	}
	instances, err := config.LoadInstanceConfigs(runtimeCfg.InstanceConfigDir)
	if err != nil {
		return fmt.Errorf("load instance configs: %w", err)
	}

	client := admin.New(runtimeCfg.AdminURL, runtimeCfg.WorkerID, runtimeCfg.HMACSecret)
	if err := a.reconcileLitestream(previousInstances, instances, runtimeCfg); err != nil {
		return fmt.Errorf("reconcile litestream: %w", err)
	}

	a.mu.Lock()
	oldCancel := a.instanceLoopCancel
	a.runtime = runtimeCfg
	a.instances = instances
	a.client = client
	baseCtx := a.runCtx
	loopCtx, loopCancel := context.WithCancel(baseCtx)
	a.instanceLoopCancel = loopCancel
	a.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	a.startInstanceLoops(loopCtx, instances)
	a.reconcileDailyFullLoops(baseCtx, runtimeCfg, instances)
	a.startDiskMonitorLoops(loopCtx, runtimeCfg, instances)

	if err := recordRuntimeReady(runtimeCfg); err != nil {
		return err
	}
	a.logger.Printf(
		"config loaded admin_url=%s worker_id=%s instances=%d",
		runtimeCfg.AdminURL,
		runtimeCfg.WorkerID,
		len(instances),
	)
	return nil
}

func (a *Agent) sendHeartbeat(ctx context.Context) error {
	runtimeCfg, instances, client := a.snapshot()
	if err := a.reconcileLitestream(nil, instances, runtimeCfg); err != nil {
		return fmt.Errorf("reconcile litestream: %w", err)
	}
	modeCounts := map[string]int{}
	for _, instance := range instances {
		modeCounts[instance.BackupMode]++
	}

	meta := map[string]any{
		"instance_count": len(instances),
		"backup_modes":   modeCounts,
		"hostname":       hostname(),
	}
	for k, v := range runtimeCfg.Meta {
		meta["config_"+k] = v
	}

	return client.Heartbeat(ctx, admin.HeartbeatRequest{
		Version: version,
		Meta:    meta,
	})
}

func (a *Agent) snapshot() (config.RuntimeConfig, []config.InstanceConfig, *admin.Client) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	instances := make([]config.InstanceConfig, len(a.instances))
	copy(instances, a.instances)
	return a.runtime, instances, a.client
}

func (a *Agent) heartbeatInterval() time.Duration {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.runtime.HeartbeatInterval <= 0 {
		return config.DefaultHeartbeatInterval
	}
	return a.runtime.HeartbeatInterval
}

func (a *Agent) startInstanceLoops(ctx context.Context, instances []config.InstanceConfig) {
	for _, instance := range instances {
		inst := instance
		go a.runMigrationSyncLoop(ctx, inst)
		switch inst.BackupMode {
		case "daily_full":
			// Daily backup workers survive unrelated configuration reloads.
		default:
			a.logger.Printf("instance %s configured for backup_mode=%s", inst.InstanceID, inst.BackupMode)
		}
	}
}

func (a *Agent) stopInstanceLoops() {
	a.mu.Lock()
	cancel := a.instanceLoopCancel
	a.instanceLoopCancel = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *Agent) SyncMigrationsOnce(ctx context.Context, instanceID string, targetVersionID string) error {
	runtimeCfg, err := config.LoadGlobalConfig(a.configPath)
	if err != nil {
		return fmt.Errorf("load global config: %w", err)
	}
	instances, err := config.LoadInstanceConfigs(runtimeCfg.InstanceConfigDir)
	if err != nil {
		return fmt.Errorf("load instance configs: %w", err)
	}
	client := admin.New(runtimeCfg.AdminURL, runtimeCfg.WorkerID, runtimeCfg.HMACSecret)

	a.mu.Lock()
	a.runtime = runtimeCfg
	a.instances = instances
	a.client = client
	a.runCtx = ctx
	a.mu.Unlock()

	var target *config.InstanceConfig
	for i := range instances {
		if instances[i].InstanceID == instanceID {
			target = &instances[i]
			break
		}
	}
	if target == nil {
		a.logger.Printf("instance %s migration sync skipped: instance config not found", instanceID)
		return nil
	}
	manifestPath := a.migrationManifestPath(instanceID)
	manifest, _, err := a.loadOrBootstrapMigrationManifest(*target, manifestPath)
	if err != nil {
		return fmt.Errorf("bootstrap migration manifest: %w", err)
	}
	_, err = a.syncMigrations(ctx, *target, manifestPath, manifest, "manual_flush", targetVersionID)
	if err != nil {
		return err
	}
	return nil
}

func (a *Agent) RunDailyFullBackupOnce(ctx context.Context, instanceID string, requests ...config.BackupRequest) error {
	var request config.BackupRequest
	if len(requests) > 0 {
		request = requests[0]
	}
	if _, err := request.Normalize(); err != nil {
		return err
	}
	runtimeCfg, err := config.LoadGlobalConfig(a.configPath)
	if err != nil {
		return fmt.Errorf("load global config: %w", err)
	}
	instances, err := config.LoadInstanceConfigs(runtimeCfg.InstanceConfigDir)
	if err != nil {
		return fmt.Errorf("load instance configs: %w", err)
	}
	client := admin.New(runtimeCfg.AdminURL, runtimeCfg.WorkerID, runtimeCfg.HMACSecret)

	a.mu.Lock()
	a.runtime = runtimeCfg
	a.instances = instances
	a.client = client
	a.runCtx = ctx
	a.mu.Unlock()

	var target *config.InstanceConfig
	for i := range instances {
		if instances[i].InstanceID == instanceID {
			target = &instances[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("instance %s config not found", instanceID)
	}
	if err := a.performFullBackup(ctx, *target, request); err != nil {
		return err
	}
	return nil
}

func hostname() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "unknown"
	}
	return name
}

var ErrMigrationSyncSuppressed = errors.New("runtime migration sync suppressed")

func recordRuntimeReady(cfg config.RuntimeConfig) error {
	if cfg.RuntimeRevision == "" {
		return nil
	}
	if err := os.MkdirAll(cfg.StateDir, 0700); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]string{"revision": cfg.RuntimeRevision})
	temp, err := os.CreateTemp(cfg.StateDir, ".agent-ready-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(payload); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), filepath.Join(cfg.StateDir, "agent-ready.json"))
}
