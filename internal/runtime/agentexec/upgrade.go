package agentexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

const (
	toolsImageTransferTimeout = 20 * time.Minute
	upgradeRollbackTimeout    = 3 * time.Minute
	upgradeMarkerName         = "upgrade-state.json"
)

type upgradeMarker struct {
	Version            int    `json:"version"`
	HostID             string `json:"host_id"`
	PreviousToolsImage string `json:"previous_tools_image"`
	TargetToolsImage   string `json:"target_tools_image"`
}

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

var hostAgentLocks sync.Map

// lockHostAgent serializes config syncs and runtime upgrades for the same host
// within this controller process. The HTTP/task busy checks cover queued work;
// this closes the small race with a synchronous sync-agent request.
func lockHostAgent(hostID string) func() {
	if strings.TrimSpace(hostID) == "" {
		hostID = "default"
	}
	value, _ := hostAgentLocks.LoadOrStore(hostID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

type hostAgentUpgradeOps interface {
	VerifyCurrent(context.Context) error
	EnsureToolsImage(context.Context, string, string) error
	ReadUpgradeMarker(context.Context) (*upgradeMarker, error)
	WriteUpgradeMarker(context.Context, *upgradeMarker) error
	RemoveUpgradeMarker(context.Context) error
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
// agent must be healthy before the first mutation. A persisted on-host upgrade
// marker allows a retry after controller interruption to resume the same target
// even if the previous container is stopped or already replaced. A failure while
// recreating the container or persisting state restores the previous manifest
// and container.
func UpgradeHostAgent(ctx context.Context, host *domain.Host, cfg corecfg.BackupRuntimeConfig, opts UpgradeHostAgentOptions) error {
	if host == nil || host.RuntimeProfile == nil {
		return errors.New("host has no rootless runtime profile")
	}
	unlock := lockHostAgent(host.ID)
	defer unlock()
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	return upgradeHostAgent(ctx, host, cfg, opts, &containerUpgradeOps{runtime: r})
}

// ClearHostAgentUpgradeMarker removes a leftover upgrade marker after an
// idempotently completed retry. It is safe when no marker exists.
func ClearHostAgentUpgradeMarker(ctx context.Context, host *domain.Host) error {
	if host == nil || host.RuntimeProfile == nil {
		return nil
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	return r.removeUpgradeMarker(ctx)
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

	marker, err := ops.ReadUpgradeMarker(ctx)
	if err != nil {
		return fmt.Errorf("read agent upgrade state: %w", err)
	}
	resuming := marker != nil
	if marker != nil {
		if marker.Version != 1 || marker.HostID != host.ID ||
			marker.PreviousToolsImage != oldProfile.ToolsImage ||
			marker.TargetToolsImage != opts.TargetToolsImage {
			return errors.New("host has an incompatible interrupted backup-agent upgrade; inspect the host before retrying")
		}
	}
	if !resuming {
		if err := ops.VerifyCurrent(ctx); err != nil {
			return fmt.Errorf("existing backup agent is not healthy: %w", err)
		}
	}
	if err := ops.EnsureToolsImage(ctx, opts.TargetToolsImage, opts.ToolsArchivePath); err != nil {
		return err
	}
	if !resuming {
		if err := ops.WriteUpgradeMarker(ctx, &upgradeMarker{
			Version:            1,
			HostID:             host.ID,
			PreviousToolsImage: oldProfile.ToolsImage,
			TargetToolsImage:   opts.TargetToolsImage,
		}); err != nil {
			return fmt.Errorf("write agent upgrade state: %w", err)
		}
	}

	targetProfile := oldProfile
	targetProfile.ToolsImage = opts.TargetToolsImage
	targetHost := *host
	targetHost.RuntimeProfile = &targetProfile

	rollback := func(cause error) error {
		if rbErr := rollbackHostAgent(ops, host, cfg, &oldProfile); rbErr != nil {
			return fmt.Errorf("%v; rollback failed: %w", cause, rbErr)
		}
		rollbackCtx, cancel := context.WithTimeout(context.Background(), upgradeRollbackTimeout)
		defer cancel()
		if rmErr := ops.RemoveUpgradeMarker(rollbackCtx); rmErr != nil {
			return fmt.Errorf("%v; restored previous backup agent; clear upgrade state: %w", cause, rmErr)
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
	if err := ops.RemoveUpgradeMarker(ctx); err != nil {
		return fmt.Errorf("upgrade completed but failed to clear agent upgrade state: %w", err)
	}
	return nil
}

func rollbackHostAgent(ops hostAgentUpgradeOps, host *domain.Host, cfg corecfg.BackupRuntimeConfig, oldProfile *domain.HostRuntimeProfile) error {
	ctx, cancel := context.WithTimeout(context.Background(), upgradeRollbackTimeout)
	defer cancel()
	rollbackHost := *host
	rollbackProfile := *oldProfile
	rollbackHost.RuntimeProfile = &rollbackProfile
	var errs []error
	if err := ops.Install(ctx, &rollbackHost, cfg); err != nil {
		errs = append(errs, fmt.Errorf("restore previous agent container: %w", err))
	}
	if err := ops.WriteRuntimeManifest(ctx, &rollbackProfile); err != nil {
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

func (o *containerUpgradeOps) ReadUpgradeMarker(ctx context.Context) (*upgradeMarker, error) {
	return o.runtime.readUpgradeMarker(ctx)
}

func (o *containerUpgradeOps) WriteUpgradeMarker(ctx context.Context, marker *upgradeMarker) error {
	return o.runtime.writeUpgradeMarker(ctx, marker)
}

func (o *containerUpgradeOps) RemoveUpgradeMarker(ctx context.Context) error {
	return o.runtime.removeUpgradeMarker(ctx)
}

func (r *containerRuntime) upgradeMarkerPath() string {
	return path.Join(r.profile.ConfigRoot, upgradeMarkerName)
}

func (r *containerRuntime) readUpgradeMarker(ctx context.Context) (*upgradeMarker, error) {
	result, err := r.runner.Run(ctx, hostruntime.Command{
		Program: "/bin/sh",
		Args: []string{"-c", `set -eu
if test -L "$1"; then printf 'invalid'; exit 0; fi
if test -e "$1"; then cat "$1"; else printf 'absent'; fi`, "pc-agent-upgrade-state", r.upgradeMarkerPath()},
	})
	if err != nil {
		return nil, errors.New("read agent upgrade state failed")
	}
	output := strings.TrimSpace(string(result.Stdout))
	if output == "absent" {
		return nil, nil
	}
	if output == "invalid" {
		return nil, errors.New("agent upgrade state must not be a symlink")
	}
	var marker upgradeMarker
	decoder := json.NewDecoder(strings.NewReader(output))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&marker); err != nil || marker.Version != 1 || marker.HostID == "" || marker.PreviousToolsImage == "" || marker.TargetToolsImage == "" {
		return nil, errors.New("invalid agent upgrade state")
	}
	return &marker, nil
}

func (r *containerRuntime) writeUpgradeMarker(ctx context.Context, marker *upgradeMarker) error {
	if marker == nil || marker.Version != 1 || marker.HostID == "" || marker.PreviousToolsImage == "" || marker.TargetToolsImage == "" {
		return errors.New("invalid agent upgrade state")
	}
	payload, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return err
	}
	return r.writeConfig(ctx, r.upgradeMarkerPath(), append(payload, '\n'))
}

func (r *containerRuntime) removeUpgradeMarker(ctx context.Context) error {
	if _, err := r.runner.Run(ctx, ownerRemove(r.upgradeMarkerPath())); err != nil {
		return errors.New("remove agent upgrade state failed")
	}
	return nil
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
