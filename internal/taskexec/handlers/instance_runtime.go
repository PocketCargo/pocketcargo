package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/ingress"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

func loadInstanceAndHost(
	ctx context.Context,
	services service.Services,
	instanceID string,
) (*domain.Instance, *domain.Host, error) {
	if instanceID == "" {
		return nil, nil, nil
	}
	if services.Instances == nil {
		return nil, nil, nil
	}

	instance, err := services.Instances.GetInstance(ctx, instanceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if instance == nil {
		return nil, nil, nil
	}

	if services.Groups == nil || services.Hosts == nil {
		return instance, nil, nil
	}

	group, err := services.Groups.GetGroup(ctx, instance.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return instance, nil, nil
		}
		return instance, nil, err
	}
	if group == nil || group.HostID == "" {
		return instance, nil, nil
	}

	host, err := services.Hosts.GetHost(ctx, group.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return instance, nil, nil
		}
		return instance, nil, err
	}

	return instance, host, nil
}

func runInstanceRuntime(
	ctx context.Context,
	host *domain.Host,
	taskType domain.TaskType,
	instance *domain.Instance,
) error {
	if host == nil || instance == nil {
		return nil
	}

	exec, err := instanceexec.NewForHost(host)
	if err != nil {
		return err
	}

	input := instanceexec.OperationInput{
		InstanceID:             instance.ID,
		ContainerID:            instance.ContainerID,
		HostPort:               instance.HostPort,
		Image:                  instance.Image,
		CurrentVersionID:       instance.CurrentVersionID,
		CurrentGeneration:      instance.CurrentGeneration,
		CurrentStorageSnapshot: instance.CurrentStorageSnapshot,
	}
	if instance.ImageDigest != "" {
		input.Image = instance.ImageDigest
	}
	if taskType == domain.TaskTypeStartInstance || taskType == domain.TaskTypeRestartInstance {
		options, err := ingress.PrepareInstance(ctx, host, instance)
		if err != nil {
			return err
		}
		input.Network = options.Network
		input.Labels = options.Labels
	}

	switch taskType {
	case domain.TaskTypeStartInstance:
		return exec.Start(ctx, input)
	case domain.TaskTypeRestartInstance:
		return exec.Restart(ctx, input)
	case domain.TaskTypeStopInstance:
		return exec.Stop(ctx, input)
	case domain.TaskTypeDestroyInstance:
		return exec.Destroy(ctx, input)
	default:
		return fmt.Errorf("unsupported instance runtime task type: %s", taskType)
	}
}

func saveInstanceRuntimeError(ctx context.Context, services service.Services, instance *domain.Instance, err error) {
	if err == nil || services.Instances == nil || instance == nil {
		return
	}

	instance.Status = domain.InstanceStatusError
	instance.LastErrorMessage = err.Error()
	_ = services.Instances.SaveInstance(ctx, instance)
}
