package agentexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

const (
	toolsImageTransferTimeout = 20 * time.Minute
	upgradeRollbackTimeout    = 3 * time.Minute
)

// UpgradeHostAgentOptions describes one explicit host runtime/agent upgrade.
// TargetToolsImage is always an immutable sha256-pinned reference. When the
// controller has a verified tools archive (preview/offline releases), its local
// path is streamed to the host Docker daemon; otherwise the digest is pulled.
type UpgradeHostAgentOptions struct {
	TargetToolsImage string
	ToolsArchivePath string
	// Activate persists the new pin after the container and on-host runtime
	// manifest have switched. A failure triggers rollback to the prior pin.
	Activate func(*domain.HostRuntimeProfile) error
}

type hostAgentUpgradeOps interface {
	VerifyCurrent(context.Context) error
	EnsureToolsImage(context.Context, string, string) error
	Install(context.Context, *domain.Host, corecfg.BackupRuntimeConfig) error
	WriteRuntimeManifest(context.Context, *domain.HostRuntimeProfile) error
}

// VerifyHostAgent checks that the host's installed container agent is running
// and matches the saved tools image pin.
func VerifyHostAgent(ctx context.Context, host *domain.Host) error {
	if host == nil || host.RuntimeProfile == nil {
		return errors.New("host has no rootless runtime profile")
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	return r.requireAgent(ctx)
}

// UpgradeHostAgent switches a rootless host to a new tools image. The existing
// agent must be healthy first. A failure while recreating the container or
// persisting state restores the previous manifest and container.
func UpgradeHostAgent(ctx context.Context, host *domain.Host, cfg corecfg.BackupRuntimeConfig, opts UpgradeHostAgentOptions) error {
	if host == nil || host.RuntimeProfile == nil {
		return errors.New("host has no rootless runtime profile")
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	return upgradeHostAgent(ctx, host, cfg, opts, &containerUpgradeOps{runtime: r})
}

func upgradeHostAgent(
	ctx context.Context,
	host *domain.Host,
	cfg corecfg.BackupRuntimeConfig,
	opts UpgradeHostAgentOptions,
	ops hostAgentUpgradeOps,
) error {
	if host == nil || host.RuntimeProfile == nil {
		return errors.New("host has no rootless runtime profile")
	}
	oldProfile := *host.RuntimeProfile
	if err := dataio.ValidateToolsImage(opts.TargetToolsImage); err != nil {
		return err
	}
	if opts.TargetToolsImage == oldProfile.ToolsImage {
		return errors.New("host runtime already uses the target tools image")
	}
	if enabled, reason := RuntimeEnabled(cfg); !enabled {
		return fmt.Errorf("%w: %s", ErrAgentRuntimeDisabled, reason)
	}
	if err := ops.VerifyCurrent(ctx); err != nil {
		return fmt.Errorf("existing backup agent is not healthy: %w", err)
	}
	if err := ops.EnsureToolsImage(ctx, opts.TargetToolsImage, opts.ToolsArchivePath); err != nil {
		return err
	}

	targetProfile := oldProfile
	targetProfile.ToolsImage = opts.TargetToolsImage
	targetHost := *host
	targetHost.RuntimeProfile = &targetProfile

	rollback := func(cause error) error {
		if rbErr := rollbackHostAgent(ops, host, cfg, &oldProfile); rbErr != nil {
			return fmt.Errorf("%v; rollback failed: %w", cause, rbErr)
		}
		return fmt.Errorf("%v; restored previous backup agent", cause)
	}

	if err := ops.Install(ctx, &targetHost, cfg); err != nil {
		return rollback(fmt.Errorf("install upgraded backup agent: %w", err))
	}
	if err := ops.WriteRuntimeManifest(ctx, &targetProfile); err != nil {
		return rollback(fmt.Errorf("write runtime manifest: %w", err))
	}
	if opts.Activate != nil {
		if err := opts.Activate(&targetProfile); err != nil {
			return rollback(fmt.Errorf("persist runtime pin: %w", err))
		}
	}
	return nil
}

func rollbackHostAgent(ops hostAgentUpgradeOps, host *domain.Host, cfg corecfg.BackupRuntimeConfig, oldProfile *domain.HostRuntimeProfile) error {
	ctx, cancel := context.WithTimeout(context.Background(), upgradeRollbackTimeout)
	defer cancel()
	var errs []error
	if err := ops.Install(ctx, host, cfg); err != nil {
		errs = append(errs, fmt.Errorf("restore previous agent container: %w", err))
	}
	if err := ops.WriteRuntimeManifest(ctx, oldProfile); err != nil {
		errs = append(errs, fmt.Errorf("restore runtime manifest: %w", err))
	}
	return errors.Join(errs...)
}

type containerUpgradeOps struct {
	runtime *containerRuntime
}

func (o *containerUpgradeOps) VerifyCurrent(ctx context.Context) error {
	return o.runtime.requireAgent(ctx)
}

func (o *containerUpgradeOps) Install(ctx context.Context, host *domain.Host, cfg corecfg.BackupRuntimeConfig) error {
	return installContainer(ctx, host, cfg)
}

func (o *containerUpgradeOps) WriteRuntimeManifest(ctx context.Context, profile *domain.HostRuntimeProfile) error {
	if profile == nil {
		return errors.New("runtime profile is required")
	}
	if err := hostruntime.Validate(profile); err != nil {
		return err
	}
	if profile.ConfigRoot != o.runtime.profile.ConfigRoot {
		return errors.New("runtime manifest config root changed")
	}
	payload, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return err
	}
	return o.runtime.writeConfig(ctx, path.Join(profile.ConfigRoot, "runtime.json"), append(payload, '\n'))
}

func (o *containerUpgradeOps) EnsureToolsImage(ctx context.Context, reference, archivePath string) error {
	return ensureContainerToolsImage(ctx, o.runtime, reference, archivePath)
}

func ensureContainerToolsImage(ctx context.Context, r *containerRuntime, reference, archivePath string) error {
	if err := dataio.ValidateToolsImage(reference); err != nil {
		return err
	}
	if _, err := r.runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", reference); err == nil {
		return nil
	}
	if strings.TrimSpace(archivePath) != "" {
		info, err := os.Lstat(archivePath)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("tools archive must be a regular local file")
		}
		file, err := os.Open(archivePath)
		if err != nil {
			return errors.New("cannot open verified tools archive")
		}
		defer file.Close()
		command := r.dockerCommand("load")
		command.Stdin = file
		command.Timeout = toolsImageTransferTimeout
		if _, err = r.runner.Run(ctx, command); err != nil {
			return errors.New("load target tools image: " + err.Error())
		}
	} else {
		if !strings.Contains(reference, "@sha256:") {
			return errors.New("target tools image requires a registry digest or verified tools archive")
		}
		command := r.dockerCommand("pull", reference)
		command.Timeout = toolsImageTransferTimeout
		if _, err := r.runner.Run(ctx, command); err != nil {
			return errors.New("pull target tools image: " + err.Error())
		}
	}
	if _, err := r.runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", reference); err != nil {
		return errors.New("target tools image is unavailable after preparation")
	}
	return nil
}

func (r *containerRuntime) dockerCommand(args ...string) hostruntime.Command {
	return hostruntime.Command{
		Program: r.profile.DockerBinary,
		Args:    append([]string{"--host", "unix://" + r.profile.DockerSocket}, args...),
	}
}
