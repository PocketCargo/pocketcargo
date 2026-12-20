package handlers

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/ingress"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type DestroyInstanceHandler struct {
	services service.Services
}

func NewDestroyInstanceHandler(services service.Services) Handler {
	return DestroyInstanceHandler{services: services}
}

func (h DestroyInstanceHandler) Type() domain.TaskType {
	return domain.TaskTypeDestroyInstance
}

func (h DestroyInstanceHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.InstanceID == "" {
		return nil
	}
	if h.services.Instances == nil {
		return nil
	}

	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil {
		return nil
	}

	if instance.RetentionState != domain.RetentionStateDeleted || instance.Status != domain.InstanceStatusDeleted {
		if boolFromPayload(task.Payload, "full_backup_on_delete") && !boolFromPayload(task.Payload, "delete_final_backup_complete") {
			if !isBackupDryRunEnabled() && instance.ContainerID != "" {
				if err := quiesceForDeletion(ctx, host, instance); err != nil {
					saveInstanceRuntimeError(ctx, h.services, instance, err)
					return err
				}
			}
			containerIDMissing := strings.TrimSpace(instance.ContainerID) == ""
			if !containerIDMissing || isBackupDryRunEnabled() {
				if _, err := runAndRecordBackup(ctx, h.services, host, instance, domain.BackupTypeFinalOnStop, task.ID); err != nil {
					saveInstanceRuntimeError(ctx, h.services, instance, fmt.Errorf("final backup failed on delete: %w", err))
					return fmt.Errorf("final backup failed on delete: %w", err)
				}
			}
			if task.Payload == nil {
				task.Payload = map[string]any{}
			}
			task.Payload["delete_final_backup_complete"] = true
			if err := h.services.Tasks.SaveTask(ctx, task); err != nil {
				return err
			}
		}

		if err := runInstanceRuntime(ctx, host, task.Type, instance); err != nil {
			saveInstanceRuntimeError(ctx, h.services, instance, err)
			return err
		}
		_ = ingress.CleanupInstanceDomains(ctx, instance)
		if host != nil && host.RuntimeProfile != nil {
			_ = ingress.RemoveOriginCert(ctx, host, instance.ID)
		}
		if err := agentexec.RemoveInstanceConfig(ctx, host, instance.ID); err != nil &&
			!errors.Is(err, context.Canceled) &&
			!errors.Is(err, agentexec.ErrAgentHostUnmanageable) {
			saveInstanceRuntimeError(ctx, h.services, instance, err)
			return err
		}

		instance.Name = domain.DeletedInstanceName(instance.Name, instance.ID)
		instance.Status = domain.InstanceStatusDeleted
		instance.RetentionState = domain.RetentionStateDeleted
		now := nowUTC()
		instance.StoppedAt = now
		purgeAfter := time.Now().UTC().Add(24 * time.Hour)
		instance.BackupPurgeAfter = &purgeAfter
		instance.HostPort = 0
		instance.ContainerID = ""
		instance.Domain = ""
		instance.DefaultDomain = ""
		instance.DomainDNSManaged = false
		instance.DomainCertMode = ""
		instance.DomainTLSCert = ""
		instance.DomainTLSKey = ""
		instance.LastErrorMessage = ""
		if err := h.services.Instances.SaveInstance(ctx, instance); err != nil {
			return err
		}
	}

	if !boolFromPayload(task.Payload, "vps_teardown") {
		return nil
	}

	groupID := task.GroupID
	if groupID == "" {
		groupID = instance.GroupID
	}
	if groupID == "" {
		return nil
	}

	instances, err := h.services.Instances.ListInstancesByGroup(ctx, groupID, 2000)
	if err != nil {
		return err
	}
	for _, item := range instances {
		if item == nil {
			continue
		}
		if item.RetentionState == domain.RetentionStateDeleted || item.Status == domain.InstanceStatusDeleted {
			continue
		}
		return nil
	}

	next := &domain.Task{
		Type:       domain.TaskTypeDestroyGroup,
		Status:     domain.TaskStatusPending,
		GroupID:    groupID,
		HostID:     task.HostID,
		MaxRetries: 3,
		Payload: map[string]any{
			"group_id":      groupID,
			"host_id":       task.HostID,
			"reason":        "user_vps_delete",
			"delete_record": true,
		},
	}
	return h.services.Tasks.SaveTask(ctx, next)
}

// Close application writers before the final DB and attachment snapshots.
func quiesceForDeletion(ctx context.Context, host *domain.Host, instance *domain.Instance) error {
	found, err := hostfs.Output(ctx, host, "docker ps --all --filter "+shellescape.Quote("name=^/"+regexp.QuoteMeta(instance.ContainerID)+"$")+" --format '{{.ID}}'")
	if err != nil {
		return err
	}
	if strings.TrimSpace(found) != "" {
		if host.RuntimeProfile != nil {
			err = runInstanceRuntime(ctx, host, domain.TaskTypeStopInstance, instance)
		} else {
			_, err = hostfs.Output(ctx, host, "docker stop --time 30 "+shellescape.Quote(instance.ContainerID))
		}
		if err != nil {
			return err
		}
	}
	paused := *instance
	paused.Status = domain.InstanceStatusStopped
	if err = agentexec.SyncInstanceConfig(ctx, host, &paused, config.LoadBackupRuntime()); err != nil && !errors.Is(err, agentexec.ErrAgentRuntimeDisabled) {
		return err
	}
	return nil
}
