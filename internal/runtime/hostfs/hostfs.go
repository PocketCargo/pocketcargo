// Package hostfs provides a thin abstraction for staging artifact files on
// a managed host. It selects an SSH or local-exec backend based on the
// host's access_mode and exposes a small set of operations (WriteFile,
// RunCommand) needed by the publish_version task to materialize per-version,
// per-generation, and per-snapshot directory trees before the container
// is started or restarted.
package hostfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
)

var (
	ErrUnsupportedAccessMode = errors.New("hostfs: unsupported host access mode")
	ErrMissingHost           = errors.New("hostfs: host is required")
)

// Operator stages files and runs commands on a host. WriteFile creates any
// missing parent directories. RunCommand executes a shell command; used for
// tarball extraction and other multi-step operations that don't fit a single
// file write.
type Operator interface {
	WriteFile(ctx context.Context, path string, content []byte, mode os.FileMode) error
	RunCommand(ctx context.Context, command string) error
	RunHostCommand(ctx context.Context, command string) error
	Layout() instanceruntime.Layout
}

// ForHost returns the appropriate Operator for the host based on access_mode.
func ForHost(host *domain.Host) (Operator, error) {
	if host == nil {
		return nil, ErrMissingHost
	}
	if host.RuntimeProfile != nil {
		mapped, err := dataio.New(host)
		if err != nil {
			return nil, err
		}
		runner, err := hostruntime.New(host)
		if err != nil {
			return nil, err
		}
		layout, err := instanceruntime.LayoutForHost(host)
		if err != nil {
			return nil, err
		}
		return mappedOperator{data: mapped, runner: runner, layout: layout}, nil
	}
	switch host.AccessMode {
	case domain.AccessModeLocal:
		return localOperator{}, nil
	case domain.AccessModeSSH:
		return sshOperator{host: host}, nil
	default:
		return nil, ErrUnsupportedAccessMode
	}
}

// Output runs a command and returns stdout without mixing diagnostics into it.
func Output(ctx context.Context, host *domain.Host, command string) (string, error) {
	if host == nil {
		return "", ErrMissingHost
	}
	if host.RuntimeProfile != nil {
		runner, err := hostruntime.New(host)
		if err != nil {
			return "", err
		}
		result, err := runner.Shell(ctx, command, nil)
		return string(result.Stdout), err
	}
	switch host.AccessMode {
	case domain.AccessModeLocal:
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("host command failed: %w: %s", err, stderr.String())
		}
		return string(out), nil
	case domain.AccessModeSSH:
		return (sshOperator{host: host}).output(ctx, command, nil)
	default:
		return "", ErrUnsupportedAccessMode
	}
}

type mappedOperator struct {
	data   *dataio.Executor
	runner *hostruntime.Runner
	layout instanceruntime.Layout
}

func (m mappedOperator) Layout() instanceruntime.Layout { return m.layout }
func (m mappedOperator) WriteFile(ctx context.Context, path string, content []byte, mode os.FileMode) error {
	return m.data.WriteFile(ctx, path, content, uint32(mode.Perm()))
}
func (m mappedOperator) RunCommand(ctx context.Context, script string) error {
	_, err := m.data.Run(ctx, script, nil)
	return err
}
func (m mappedOperator) RunHostCommand(ctx context.Context, script string) error {
	_, err := m.runner.Shell(ctx, script, nil)
	return err
}
func (localOperator) Layout() instanceruntime.Layout {
	return instanceruntime.Layout{Root: instanceruntime.RootDir()}
}
func (l localOperator) RunHostCommand(ctx context.Context, script string) error {
	return l.RunCommand(ctx, script)
}
func (sshOperator) Layout() instanceruntime.Layout {
	return instanceruntime.Layout{Root: instanceruntime.RootDir()}
}
func (s sshOperator) RunHostCommand(ctx context.Context, script string) error {
	return s.runCommand(ctx, script, nil)
}
