package handlers

import (
	"context"
	"errors"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

type StartInstanceHandler struct {
	services service.Services
}

func NewStartInstanceHandler(services service.Services) Handler {
	return StartInstanceHandler{services: services}
}

func (h StartInstanceHandler) Type() domain.TaskType {
	return domain.TaskTypeStartInstance
}

func (h StartInstanceHandler) Handle(ctx context.Context, task *domain.Task) error {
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
	if strings.TrimSpace(instance.ContainerID) == "" {
		instance.ContainerID = defaultContainerID(instance.ID)
	}

	if err := runInstanceRuntime(ctx, host, task.Type, instance); err != nil {
		saveInstanceRuntimeError(ctx, h.services, instance, err)
		return err
	}
	runningConfig := *instance
	runningConfig.Status = domain.InstanceStatusRunning
	if syncErr := agentexec.SyncInstanceConfig(ctx, host, &runningConfig, config.LoadBackupRuntime()); syncErr != nil &&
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

// defaultContainerID is the fallback name used when an instance is started
// without having gone through publish (no version/generation/snapshot numbers
// to encode). publish_version always overwrites instance.ContainerID with the
// fully versioned form before chaining start, so this only fires for the
// legacy "start without publish" path.
func defaultContainerID(instanceID string) string {
	return instanceruntime.ContainerName(instanceID, 0, 0, 0)
}
