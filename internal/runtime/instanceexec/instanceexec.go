package instanceexec

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/defaults"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	localexec "github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec/local"
	sshexec "github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec/ssh"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

var (
	ErrUnsupportedAccessMode = errors.New("unsupported host access mode for instance runtime")
	ErrMissingHost           = errors.New("host is required for instance runtime")
)

type OperationInput struct {
	InstanceID             string
	ContainerID            string
	HostPort               int
	Image                  string
	CurrentVersionID       string
	CurrentGeneration      string
	CurrentStorageSnapshot string
	Network                string
	Labels                 map[string]string
}

type LogsInput struct {
	InstanceID  string
	ContainerID string
	Tail        int
	Since       string
	Timestamps  bool
}

type Executor interface {
	Start(context.Context, OperationInput) error
	Restart(context.Context, OperationInput) error
	Stop(context.Context, OperationInput) error
	Destroy(context.Context, OperationInput) error
	Logs(context.Context, LogsInput) (string, error)
}

type localAdapter struct {
	raw *localexec.Executor
}

func (a localAdapter) Start(ctx context.Context, input OperationInput) error {
	return a.raw.Start(ctx, localexec.StartInput{
		InstanceID:             input.InstanceID,
		ContainerID:            input.ContainerID,
		HostPort:               input.HostPort,
		Image:                  resolveInstanceImage(input.Image),
		CurrentVersionID:       input.CurrentVersionID,
		CurrentGeneration:      input.CurrentGeneration,
		CurrentStorageSnapshot: input.CurrentStorageSnapshot,
		Network:                input.Network,
		Labels:                 input.Labels,
	})
}

func (a localAdapter) Restart(ctx context.Context, input OperationInput) error {
	return a.raw.Restart(ctx, input.ContainerID)
}

func (a localAdapter) Stop(ctx context.Context, input OperationInput) error {
	return a.raw.Stop(ctx, input.ContainerID)
}

func (a localAdapter) Destroy(ctx context.Context, input OperationInput) error {
	return a.raw.Destroy(ctx, input.ContainerID)
}

func (a localAdapter) Logs(ctx context.Context, input LogsInput) (string, error) {
	return a.raw.Logs(ctx, localexec.LogsInput{
		ContainerID: input.ContainerID,
		Tail:        input.Tail,
		Since:       input.Since,
		Timestamps:  input.Timestamps,
	})
}

type sshAdapter struct {
	raw *sshexec.Executor
}

func (a sshAdapter) Start(ctx context.Context, input OperationInput) error {
	return a.raw.Start(ctx, sshexec.StartInput{
		InstanceID:             input.InstanceID,
		ContainerID:            input.ContainerID,
		HostPort:               input.HostPort,
		Image:                  resolveInstanceImage(input.Image),
		CurrentVersionID:       input.CurrentVersionID,
		CurrentGeneration:      input.CurrentGeneration,
		CurrentStorageSnapshot: input.CurrentStorageSnapshot,
		Network:                input.Network,
		Labels:                 input.Labels,
	})
}

func (a sshAdapter) Restart(ctx context.Context, input OperationInput) error {
	return a.raw.Restart(ctx, input.ContainerID)
}

func (a sshAdapter) Stop(ctx context.Context, input OperationInput) error {
	return a.raw.Stop(ctx, input.ContainerID)
}

func (a sshAdapter) Destroy(ctx context.Context, input OperationInput) error {
	return a.raw.Destroy(ctx, input.ContainerID)
}

func (a sshAdapter) Logs(ctx context.Context, input LogsInput) (string, error) {
	return a.raw.Logs(ctx, sshexec.LogsInput{
		ContainerID: input.ContainerID,
		Tail:        input.Tail,
		Since:       input.Since,
		Timestamps:  input.Timestamps,
	})
}

func NewForHost(host *domain.Host) (Executor, error) {
	if host == nil {
		return nil, ErrMissingHost
	}
	if host.RuntimeProfile != nil {
		return newRootless(host)
	}

	switch host.AccessMode {
	case domain.AccessModeLocal:
		return localAdapter{raw: localexec.NewRaw()}, nil
	case domain.AccessModeSSH:
		return sshAdapter{raw: sshexec.NewRaw(sshexec.Config{
			Host:               strings.TrimSpace(host.IP),
			Port:               host.SSHPort,
			User:               strings.TrimSpace(host.SSHUser),
			SSHKey:             host.SSHKey,
			HostKeyFingerprint: strings.TrimSpace(host.SSHKeyFingerprint),
		})}, nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedAccessMode, host.AccessMode)
	}
}

func resolveInstanceImage(value string) string {
	image := strings.TrimSpace(value)
	if image != "" {
		return image
	}

	if configured := strings.TrimSpace(settings.Get(settings.KeyRuntimeInstanceImage)); configured != "" {
		return configured
	}

	return defaults.DefaultPocketBaseImage
}
