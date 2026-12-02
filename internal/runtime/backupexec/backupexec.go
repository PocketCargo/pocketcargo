package backupexec

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	localexec "github.com/pocketcargo/pocketcargo/internal/runtime/backupexec/local"
	sshexec "github.com/pocketcargo/pocketcargo/internal/runtime/backupexec/ssh"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

var (
	ErrUnsupportedAccessMode = errors.New("unsupported host access mode for backup runtime")
	ErrMissingHost           = errors.New("host is required for backup runtime")
)

type OperationInput struct {
	InstanceID  string
	ContainerID string
}

type Result struct {
	StoragePath string
	FileSize    int64
}

type Executor interface {
	Create(context.Context, OperationInput) (Result, error)
}

type localAdapter struct {
	raw *localexec.Executor
}

func (a localAdapter) Create(ctx context.Context, input OperationInput) (Result, error) {
	res, err := a.raw.Create(ctx, input.InstanceID, input.ContainerID)
	if err != nil {
		return Result{}, err
	}
	return Result{
		StoragePath: res.StoragePath,
		FileSize:    res.FileSize,
	}, nil
}

type sshAdapter struct {
	raw *sshexec.Executor
}

func (a sshAdapter) Create(ctx context.Context, input OperationInput) (Result, error) {
	res, err := a.raw.Create(ctx, input.InstanceID, input.ContainerID)
	if err != nil {
		return Result{}, err
	}
	return Result{
		StoragePath: res.StoragePath,
		FileSize:    res.FileSize,
	}, nil
}

func NewForHost(host *domain.Host) (Executor, error) {
	if host == nil {
		return nil, ErrMissingHost
	}
	if host.RuntimeProfile != nil {
		return nil, hostruntime.ErrRuntimeNotIntegrated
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
