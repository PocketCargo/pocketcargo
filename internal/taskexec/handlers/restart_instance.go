package handlers

import (
	"context"
	"errors"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type RestartInstanceHandler struct {
	services service.Services
}

func NewRestartInstanceHandler(services service.Services) Handler {
	return RestartInstanceHandler{services: services}
}

func (h RestartInstanceHandler) Type() domain.TaskType {
	return domain.TaskTypeRestartInstance
}

func (h RestartInstanceHandler) Handle(ctx context.Context, task *domain.Task) error {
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

	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		return nil
	}

	if err := runInstanceRuntime(ctx, host, task.Type, instance); err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}

	running := *instance
	running.Status = domain.InstanceStatusRunning
	if syncErr := agentexec.SyncInstanceConfig(ctx, host, &running, config.LoadBackupRuntime()); syncErr != nil &&
		!errors.Is(syncErr, agentexec.ErrAgentRuntimeDisabled) &&
		!errors.Is(syncErr, agentexec.ErrAgentHostUnmanageable) {
		saveInstanceRuntimeError(ctx, h.services, instance, syncErr)
		return syncErr
	}
	instance.Status = domain.InstanceStatusRunning
	instance.RetentionState = domain.RetentionStateActive
	instance.StoppedAt = nil
	instance.LastErrorMessage = ""

	return h.services.Instances.SaveInstance(ctx, instance)
}
