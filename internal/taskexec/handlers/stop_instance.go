package handlers

import (
	"context"
	"errors"
	"fmt"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type StopInstanceHandler struct {
	services service.Services
}

func NewStopInstanceHandler(services service.Services) Handler {
	return StopInstanceHandler{services: services}
}

func (h StopInstanceHandler) Type() domain.TaskType {
	return domain.TaskTypeStopInstance
}

func (h StopInstanceHandler) Handle(ctx context.Context, task *domain.Task) error {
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

	if instance.RetentionState != domain.RetentionStateDeleted && instance.Status != domain.InstanceStatusDeleted {
		if instance.Status != domain.InstanceStatusStopped {
			if err := runInstanceRuntime(ctx, host, task.Type, instance); err != nil {
				saveInstanceRuntimeError(ctx, h.services, instance, err)
				return err
			}
		}

		if boolFromPayload(task.Payload, "full_backup_on_stop") {
			containerIDMissing := strings.TrimSpace(instance.ContainerID) == ""
			if !(containerIDMissing && boolFromPayload(task.Payload, "vps_teardown") && !isBackupDryRunEnabled()) {
				if _, err := runAndRecordBackup(ctx, h.services, host, instance, domain.BackupTypeFinalOnStop, task.ID); err != nil {
					saveInstanceRuntimeError(ctx, h.services, instance, fmt.Errorf("final backup failed on stop: %w", err))
					return fmt.Errorf("final backup failed on stop: %w", err)
				}
			}
		}

		if host != nil && host.RuntimeProfile != nil {
			paused := *instance
			paused.Status = domain.InstanceStatusStopped
			if err := agentexec.SyncInstanceConfig(ctx, host, &paused, config.LoadBackupRuntime()); err != nil && !errors.Is(err, agentexec.ErrAgentRuntimeDisabled) {
				saveInstanceRuntimeError(ctx, h.services, instance, err)
				return err
			}
		}
		instance.Status = domain.InstanceStatusStopped
		instance.RetentionState = domain.RetentionStateStopped
		instance.StoppedAt = nowUTC()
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

	next := &domain.Task{
		Type:       domain.TaskTypeDestroyInstance,
		Status:     domain.TaskStatusPending,
		InstanceID: instance.ID,
		GroupID:    groupID,
		HostID:     task.HostID,
		MaxRetries: 3,
		Payload: map[string]any{
			"instance_id":   instance.ID,
			"group_id":      groupID,
			"host_id":       task.HostID,
			"delete_record": true,
			"reason":        "user_vps_delete",
			"vps_teardown":  true,
		},
	}
	return h.services.Tasks.SaveTask(ctx, next)
}
