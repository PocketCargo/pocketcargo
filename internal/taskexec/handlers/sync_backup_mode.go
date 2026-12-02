package handlers

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type SyncBackupModeHandler struct {
	services service.Services
}

func NewSyncBackupModeHandler(services service.Services) Handler {
	return SyncBackupModeHandler{services: services}
}

func (h SyncBackupModeHandler) Type() domain.TaskType {
	return domain.TaskTypeSyncBackupMode
}

func (h SyncBackupModeHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.InstanceID == "" {
		return nil
	}
	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil || host == nil {
		return nil
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		return nil
	}
	err = agentexec.SyncInstanceConfig(ctx, host, instance, config.LoadBackupRuntime())
	if errors.Is(err, agentexec.ErrAgentRuntimeDisabled) || errors.Is(err, agentexec.ErrAgentHostUnmanageable) {
		return nil
	}
	return err
}
