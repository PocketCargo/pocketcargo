package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/pocketcargo/pocketcargo/internal/agent/agent"
	"github.com/pocketcargo/pocketcargo/internal/agent/config"
	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
)

func main() {
	var showVersion bool
	flag.BoolVar(&showVersion, "version", false, "Print the agent release version and exit")
	var configPath string
	var syncMigrationsInstanceID string
	var syncMigrationsTargetVersionID string
	var runDailyFullOnceInstanceID string
	var backupRequest config.BackupRequest
	flag.StringVar(&backupRequest.BackupID, "backup-id", "", "Controller-allocated backup id")
	flag.StringVar(&backupRequest.TaskID, "backup-task-id", "", "Controller task id")
	flag.StringVar(&backupRequest.Type, "backup-type", "", "manual, final_on_stop or daily_full")
	flag.StringVar(&configPath, "config", "/etc/pocketcargo/backup-agent/config.json", "Path to the global backup-agent config file")
	flag.StringVar(&syncMigrationsInstanceID, "sync-migrations", "", "Run a one-shot runtime migration sync for the specified instance id and exit")
	flag.StringVar(&syncMigrationsTargetVersionID, "sync-migrations-target-version", "", "When running one-shot runtime migration sync, import into this draft version id")
	flag.StringVar(&runDailyFullOnceInstanceID, "run-daily-full-once", "", "Run a one-shot daily full backup for the specified instance id and exit")
	flag.Parse()
	if showVersion {
		fmt.Printf("pocketcargo-agent %s (%s, %s)\n", buildinfo.Version, buildinfo.Commit, buildinfo.Date)
		return
	}

	logger := log.New(os.Stdout, "backup-agent: ", log.LstdFlags|log.Lmicroseconds)
	a := agent.New(configPath, logger)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if syncMigrationsInstanceID != "" {
		if err := a.SyncMigrationsOnce(ctx, syncMigrationsInstanceID, syncMigrationsTargetVersionID); err != nil {
			logger.Printf("fatal: %v", err)
			os.Exit(1)
		}
		return
	}

	if runDailyFullOnceInstanceID != "" {
		if err := a.RunDailyFullBackupOnce(ctx, runDailyFullOnceInstanceID, backupRequest); err != nil {
			logger.Printf("fatal: %v", err)
			os.Exit(1)
		}
		return
	}

	reloadCh := make(chan os.Signal, 1)
	signal.Notify(reloadCh, syscall.SIGHUP)
	defer signal.Stop(reloadCh)

	if err := a.Run(ctx, reloadCh); err != nil {
		logger.Printf("fatal: %v", err)
		os.Exit(1)
	}
}
