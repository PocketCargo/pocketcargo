package agent

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/agent/admin"
	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

const (
	hostDiskMonitorInterval     = 2 * time.Minute
	instanceDiskMonitorInterval = 5 * time.Minute
)

func (a *Agent) startDiskMonitorLoops(ctx context.Context, runtimeCfg config.RuntimeConfig, instances []config.InstanceConfig) {
	go a.runHostDiskLoop(ctx, runtimeCfg)
	for _, instance := range instances {
		inst := instance
		if inst.DiskLimitMB > 0 {
			go a.runInstanceDiskLoop(ctx, inst)
		}
	}
}

func (a *Agent) runHostDiskLoop(ctx context.Context, runtimeCfg config.RuntimeConfig) {
	hostID := stringsTrim(runtimeCfg.Meta["host_id"])
	if hostID == "" {
		return
	}
	path := stringsTrim(runtimeCfg.Meta["disk_monitor_path"])
	if path == "" {
		path = "/"
	}
	a.reportHostDiskStatus(ctx, hostID, path)
	ticker := time.NewTicker(hostDiskMonitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reportHostDiskStatus(ctx, hostID, path)
		}
	}
}

func (a *Agent) reportHostDiskStatus(ctx context.Context, hostID string, path string) {
	_, _, client := a.snapshot()
	if client == nil {
		return
	}
	used, total, available, err := statfsUsage(path)
	if err != nil {
		a.logger.Printf("host disk monitor failed host_id=%s path=%s err=%v", hostID, path, err)
		return
	}
	status := "ok"
	if total > 0 {
		usage := float64(used) / float64(total)
		if usage >= 0.95 {
			status = "critical"
		} else if usage >= 0.85 {
			status = "warning"
		}
	}
	err = client.UpdateHostDiskStatus(ctx, hostID, admin.HostDiskStatusRequest{
		Status:         status,
		CheckedAt:      time.Now().UTC().Format(time.RFC3339),
		UsedBytes:      used,
		TotalBytes:     total,
		AvailableBytes: available,
		Details: map[string]any{
			"path": path,
		},
	})
	if err != nil {
		a.logger.Printf("host disk status update failed host_id=%s err=%v", hostID, err)
	}
}

func (a *Agent) runInstanceDiskLoop(ctx context.Context, inst config.InstanceConfig) {
	a.reportInstanceDiskStatus(ctx, inst)
	ticker := time.NewTicker(instanceDiskMonitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reportInstanceDiskStatus(ctx, inst)
		}
	}
}

func (a *Agent) reportInstanceDiskStatus(ctx context.Context, inst config.InstanceConfig) {
	_, _, client := a.snapshot()
	if client == nil {
		return
	}
	dataDir := stringsTrim(inst.RuntimePaths.DataDir)
	if dataDir == "" {
		return
	}
	used, err := dirSizeBytes(dataDir)
	if err != nil {
		a.logger.Printf("instance disk monitor failed instance_id=%s dir=%s err=%v", inst.InstanceID, dataDir, err)
		return
	}
	limitBytes := int64(inst.DiskLimitMB) * 1024 * 1024
	status := "ok"
	if limitBytes > 0 {
		if used >= limitBytes {
			status = "exceeded"
		} else if float64(used)/float64(limitBytes) >= 0.85 {
			status = "warning"
		}
	}
	err = client.UpdateInstanceDiskStatus(ctx, inst.InstanceID, admin.InstanceDiskStatusRequest{
		Status:     status,
		CheckedAt:  time.Now().UTC().Format(time.RFC3339),
		UsedBytes:  used,
		LimitBytes: limitBytes,
		Details: map[string]any{
			"data_dir":      dataDir,
			"disk_limit_mb": inst.DiskLimitMB,
		},
	})
	if err != nil {
		a.logger.Printf("instance disk status update failed instance_id=%s err=%v", inst.InstanceID, err)
	}
}

func statfsUsage(path string) (used int64, total int64, available int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, 0, err
	}
	total = int64(st.Blocks) * int64(st.Bsize)
	available = int64(st.Bavail) * int64(st.Bsize)
	used = total - available
	return used, total, available, nil
}

func dirSizeBytes(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("walk dir size: %w", err)
	}
	return total, nil
}

func stringsTrim(v string) string {
	return strings.TrimSpace(v)
}
