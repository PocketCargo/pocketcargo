package agentexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/pocketbase/tools/security"
	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

var resourceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$`)

type containerRuntime struct {
	host    *domain.Host
	profile domain.HostRuntimeProfile
	runner  *hostruntime.Runner
	data    *dataio.Executor
	name    string
}

func newContainerRuntime(host *domain.Host) (*containerRuntime, error) {
	runner, err := hostruntime.New(host)
	if err != nil {
		return nil, err
	}
	if !hostruntime.IsRootless(host) {
		return nil, errors.New("container agent requires a rootless runtime")
	}
	if !resourceID.MatchString(host.ID) {
		return nil, errors.New("container agent requires a saved host ID")
	}
	data, err := dataio.New(host)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(host.ID + "\x00" + host.RuntimeProfile.InstanceRoot))
	return &containerRuntime{host: host, profile: *host.RuntimeProfile, runner: runner, data: data, name: "pc-agent-" + hex.EncodeToString(sum[:8])}, nil
}

func (r *containerRuntime) configPath() string  { return path.Join(r.profile.ConfigRoot, "config.json") }
func (r *containerRuntime) instanceDir() string { return path.Join(r.profile.ConfigRoot, "instances") }

func (r *containerRuntime) prepare(ctx context.Context) error {
	if _, err := r.data.Run(ctx, ":", nil); err != nil {
		return err
	}
	for _, root := range []string{r.profile.ConfigRoot, r.profile.StateRoot} {
		_, err := r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; p="$1"; while test "$p" != /; do test ! -L "$p"; p=$(dirname "$p"); done; mkdir -p "$1"; test "$(readlink -f "$1")" = "$1"; test "$(stat -c %u "$1")" = "$2"`, "pc-agent-root", root, strconv.Itoa(r.profile.OwnerUID)}})
		if err != nil {
			return fmt.Errorf("prepare agent owner directory: %w", err)
		}
	}
	return nil
}

// Sensitive owner files are not put in Docker arguments, environment flags or
// the mapped application tree. ConfigRoot is mounted read-only in the agent.
func (r *containerRuntime) writeConfig(ctx context.Context, target string, payload []byte) error {
	if path.Clean(target) != target || !strings.HasPrefix(target, r.profile.ConfigRoot+"/") {
		return errors.New("invalid agent configuration path")
	}
	_, err := r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; parent=$(dirname "$1"); mkdir -p "$parent"; test "$(readlink -f "$parent")" = "$parent"; tmp=$(mktemp "$parent/.pc-config-XXXXXXXX"); trap 'rm -f "$tmp"' EXIT; cat > "$tmp"; chmod 600 "$tmp"; mv -f "$tmp" "$1"`, "pc-agent-config", target}, Stdin: bytes.NewReader(payload)})
	return err
}

func (r *containerRuntime) global(cfg corecfg.BackupRuntimeConfig, revision string) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(renderGlobalConfig(r.host, cfg), &doc); err != nil {
		return nil, err
	}
	doc["litestream_mode"] = "process"
	doc["runtime_revision"] = revision
	doc["instance_config_dir"] = r.instanceDir()
	doc["state_dir"] = r.profile.StateRoot
	doc["meta"].(map[string]any)["disk_monitor_path"] = r.profile.InstanceRoot
	return json.MarshalIndent(doc, "", "  ")
}

func (r *containerRuntime) inspect(ctx context.Context) (map[string]json.RawMessage, bool, error) {
	result, err := r.runner.Docker(ctx, "ps", "--all", "--filter", "name=^/"+r.name+"$", "--format", "{{.ID}}")
	if err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(string(result.Stdout)) == "" {
		return nil, false, nil
	}
	result, err = r.runner.Docker(ctx, "container", "inspect", "--format", "{{json .}}", r.name)
	if err != nil {
		return nil, false, err
	}
	var info map[string]json.RawMessage
	if err = json.Unmarshal(result.Stdout, &info); err != nil {
		return nil, false, errors.New("invalid agent container metadata")
	}
	var config struct {
		Labels map[string]string
		User   string
	}
	if err = json.Unmarshal(info["Config"], &config); err != nil {
		return nil, false, err
	}
	if config.User != "0:0" {
		return nil, false, errors.New("agent container identity changed")
	}
	if config.Labels["pc.runtime"] != "rootless-agent" || config.Labels["pc.host_id"] != r.host.ID {
		return nil, false, errors.New("existing container is not this host's backup agent")
	}
	var mounts []struct {
		Source, Destination, Type string
		RW                        bool
	}
	if err = json.Unmarshal(info["Mounts"], &mounts); err != nil {
		return nil, false, err
	}
	expected := map[string]bool{r.profile.InstanceRoot: true, r.profile.ConfigRoot: false, r.profile.StateRoot: true}

	count := 0
	for _, mount := range mounts {
		if mount.Type == "tmpfs" && mount.Destination == "/tmp" {
			continue
		}
		rw, ok := expected[mount.Source]
		if mount.Type != "bind" || !ok || mount.Source != mount.Destination || mount.RW != rw {
			return nil, false, errors.New("agent container layout changed; explicit migration required")
		}
		count++
	}
	if count != len(expected) {
		return nil, false, errors.New("agent container mounts are incomplete")
	}
	var isolation struct {
		Privileged, ReadonlyRootfs bool
		CapAdd, CapDrop            []string
		PidMode, NetworkMode       string
	}
	if err = json.Unmarshal(info["HostConfig"], &isolation); err != nil {
		return nil, false, err
	}
	if isolation.Privileged || !isolation.ReadonlyRootfs || isolation.PidMode != "" || isolation.NetworkMode == "host" || strings.HasPrefix(isolation.NetworkMode, "container:") {
		return nil, false, errors.New("agent container isolation changed")
	}
	if len(isolation.CapAdd) != 1 || strings.TrimPrefix(isolation.CapAdd[0], "CAP_") != "DAC_OVERRIDE" || len(isolation.CapDrop) != 1 || isolation.CapDrop[0] != "ALL" {
		return nil, false, errors.New("agent container capabilities changed")
	}

	return info, true, nil
}

func (r *containerRuntime) requireAgent(ctx context.Context) error {
	info, exists, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("rootless backup agent is not installed")
	}
	var state struct{ Running bool }
	if err = json.Unmarshal(info["State"], &state); err != nil {
		return err
	}
	if !state.Running {
		return errors.New("rootless backup agent is not running")
	}

	image, err := r.runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", r.profile.ToolsImage)
	if err != nil {
		return err
	}
	var actual string
	_ = json.Unmarshal(info["Image"], &actual)
	if actual != strings.TrimSpace(string(image.Stdout)) {
		return errors.New("agent tools image changed; run agent installation first")
	}
	return nil
}

func (r *containerRuntime) waitReady(ctx context.Context, revision string) error {
	deadlineCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		result, err := r.runner.Run(deadlineCtx, hostruntime.Command{Program: "/bin/cat", Args: []string{path.Join(r.profile.StateRoot, "agent-ready.json")}})
		var ready struct{ Revision string }
		if err == nil && json.Unmarshal(result.Stdout, &ready) == nil && ready.Revision == revision {
			return nil
		}
		select {
		case <-deadlineCtx.Done():
			return errors.New("backup agent did not acknowledge its configuration")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func installContainer(ctx context.Context, host *domain.Host, cfg corecfg.BackupRuntimeConfig) error {
	if enabled, reason := RuntimeEnabled(cfg); !enabled {
		return fmt.Errorf("%w: %s", ErrAgentRuntimeDisabled, reason)
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	if err = r.prepare(ctx); err != nil {
		return err
	}
	if err = r.claim(ctx); err != nil {
		return err
	}
	revision := security.RandomString(24)
	payload, err := r.global(cfg, revision)
	if err != nil {
		return err
	}
	if err = r.writeConfig(ctx, r.configPath(), payload); err != nil {
		return err
	}
	_, err = r.runner.Run(ctx, hostruntime.Command{Program: "mkdir", Args: []string{"-p", r.instanceDir()}})
	if err != nil {
		return err
	}
	image, err := r.runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", r.profile.ToolsImage)
	if err != nil {
		return err
	}
	info, exists, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	if exists {
		var currentImage string
		_ = json.Unmarshal(info["Image"], &currentImage)
		if currentImage != strings.TrimSpace(string(image.Stdout)) {
			if _, err = r.runner.Docker(ctx, "stop", "--time", "30", r.name); err != nil {
				return err
			}
			if _, err = r.runner.Docker(ctx, "rm", r.name); err != nil {
				return err
			}
			exists = false
		}
	}
	if !exists {
		args := []string{"run", "-d", "--name", r.name, "--restart", "always", "--label", "pc.runtime=rootless-agent", "--label", "pc.host_id=" + host.ID, "--user", "0:0", "--cap-drop", "ALL", "--cap-add", "DAC_OVERRIDE", "--security-opt", "no-new-privileges", "--read-only", "--tmpfs", "/tmp:rw,nosuid,nodev,size=64m"}
		for _, root := range []string{r.profile.InstanceRoot, r.profile.ConfigRoot, r.profile.StateRoot} {
			spec := "type=bind,src=" + root + ",dst=" + root
			if root == r.profile.ConfigRoot {
				spec += ",readonly"
			}
			args = append(args, "--mount", spec)
		}
		args = append(args, "--entrypoint", remoteBinaryPath, r.profile.ToolsImage, "-config", r.configPath())
		if _, err = r.runner.Docker(ctx, args...); err != nil {
			return err
		}
	} else {
		// The agent must recover even if it exited before dockerd during host
		// shutdown; otherwise "unless-stopped" can leave backups disabled after
		// reboot. Migrate existing containers from older installations too.
		if _, err = r.runner.Docker(ctx, "update", "--restart", "always", r.name); err != nil {
			return fmt.Errorf("ensure agent restart policy: %w", err)
		}
		var state struct{ Running bool }
		_ = json.Unmarshal(info["State"], &state)
		if !state.Running {
			if _, err = r.runner.Docker(ctx, "start", r.name); err != nil {
				return err
			}
		} else {
			if _, err = r.runner.Docker(ctx, "kill", "--signal", "HUP", r.name); err != nil {
				return err
			}
		}
	}
	return r.waitReady(ctx, revision)
}

func syncContainerConfig(ctx context.Context, host *domain.Host, instance *domain.Instance, cfg corecfg.BackupRuntimeConfig) error {
	if enabled, reason := RuntimeEnabled(cfg); !enabled {
		return fmt.Errorf("%w: %s", ErrAgentRuntimeDisabled, reason)
	}
	if !resourceID.MatchString(instance.ID) {
		return errors.New("invalid instance ID")
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	paths, err := instancePaths(host, instance)
	if err != nil {
		return err
	}
	doc := buildInstanceConfig(instance, cfg)
	doc["paused"] = instance.Status != domain.InstanceStatusRunning
	doc["db_path"] = paths.DBPath
	doc["runtime_paths"] = map[string]string{"hooks_dir": paths.HooksDir, "migrations_dir": paths.MigrationsDir, "data_dir": paths.DataDir, "storage_dir": paths.StorageDir}
	// Global storage is authoritative; do not duplicate credentials per instance.
	doc["storage"] = map[string]any{"object_prefix": buildInstanceObjectPrefix(cfg.Storage.ObjectPrefix, instance.ID, instance.CurrentGeneration)}
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err = r.writeConfig(ctx, path.Join(r.instanceDir(), instance.ID+".json"), payload); err != nil {
		return err
	}
	revision := security.RandomString(24)
	payload, err = r.global(cfg, revision)
	if err != nil {
		return err
	}
	if err = r.writeConfig(ctx, r.configPath(), payload); err != nil {
		return err
	}
	if err = r.requireAgent(ctx); err != nil {
		return err
	}
	if _, err = r.runner.Docker(ctx, "update", "--restart", "always", r.name); err != nil {
		return fmt.Errorf("ensure agent restart policy: %w", err)
	}
	if _, err = r.runner.Docker(ctx, "kill", "--signal", "HUP", r.name); err != nil {
		return err
	}
	return r.waitReady(ctx, revision)
}

func removeContainerConfig(ctx context.Context, host *domain.Host, instanceID string) error {
	if !resourceID.MatchString(instanceID) {
		return errors.New("invalid instance ID")
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	if _, err = r.runner.Run(ctx, ownerRemove(path.Join(r.instanceDir(), instanceID+".json"))); err != nil {
		return err
	}
	info, exists, err := r.inspect(ctx)
	if err != nil || !exists {
		return err
	}
	var state struct{ Running bool }
	if err = json.Unmarshal(info["State"], &state); err != nil {
		return err
	}
	if !state.Running {
		return nil
	}
	result, err := r.runner.Run(ctx, hostruntime.Command{Program: "/bin/cat", Args: []string{r.configPath()}})
	if err != nil {
		return err
	}
	var doc map[string]any
	if err = json.Unmarshal(result.Stdout, &doc); err != nil {
		return errors.New("invalid agent global configuration")
	}
	revision := security.RandomString(24)
	doc["runtime_revision"] = revision
	payload, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err = r.writeConfig(ctx, r.configPath(), payload); err != nil {
		return err
	}
	if _, err = r.runner.Docker(ctx, "kill", "--signal", "HUP", r.name); err != nil {
		return err
	}
	return r.waitReady(ctx, revision)
}

func dailyFullContainer(ctx context.Context, host *domain.Host, instanceID string, requestArgs []string) error {
	if !resourceID.MatchString(instanceID) {
		return errors.New("invalid instance ID")
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	if err = r.requireAgent(ctx); err != nil {
		return err
	}
	args := []string{"exec", r.name, remoteBinaryPath, "-config", r.configPath(), "-run-daily-full-once", instanceID}
	args = append(args, requestArgs...)
	_, err = r.runner.Docker(ctx, args...)
	return err
}

// claim prevents two independent controller installations from overwriting the
// same owner's agent configuration. The binding contains only the saved host ID.
func (r *containerRuntime) claim(ctx context.Context) error {
	result, err := r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `if test -e "$1"; then cat "$1"; fi`, "pc-agent-existing", r.configPath()}})
	if err != nil {
		return err
	}
	if len(result.Stdout) > 0 {
		var doc struct {
			WorkerID string `json:"worker_id"`
		}
		if json.Unmarshal(result.Stdout, &doc) != nil || doc.WorkerID != "backup-agent-"+r.host.ID {
			return errors.New("runtime already contains another agent configuration; detach it explicitly first")
		}
	}
	_, err = r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; if (set -C; printf '%s\n' "$2" > "$1") 2>/dev/null; then :; else test ! -L "$1"; test "$(cat "$1")" = "$2"; fi`, "pc-agent-claim", path.Join(r.profile.ConfigRoot, "host-binding"), r.host.ID}})
	if err != nil {
		return errors.New("runtime configuration is claimed by another host")
	}
	return nil
}

// Uninstall removes only this host's agent and secrets. Docker, application
// data, recovery state and the ordinary account's installation manifest remain.
func Uninstall(ctx context.Context, host *domain.Host) error {
	if host == nil || host.RuntimeProfile == nil {
		return nil
	}
	r, err := newContainerRuntime(host)
	if err != nil {
		return err
	}
	binding := path.Join(r.profile.ConfigRoot, "host-binding")
	result, err := r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `if test -e "$1"; then cat "$1"; fi`, "pc-agent-binding", binding}})
	if err != nil {
		return err
	}
	info, exists, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	if len(result.Stdout) > 0 && strings.TrimSpace(string(result.Stdout)) != host.ID {
		// A rejected attachment has never owned this runtime. Removing its database
		// record is safe only when it has no agent; leave the foreign binding intact.
		if !exists {
			return nil
		}
		return errors.New("cannot remove another host's runtime binding")
	}
	result, err = r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `if test -e "$1"; then cat "$1"; fi`, "pc-agent-config", r.configPath()}})
	if err != nil {
		return err
	}
	if len(result.Stdout) > 0 {
		var doc struct {
			WorkerID string `json:"worker_id"`
		}
		if json.Unmarshal(result.Stdout, &doc) != nil || doc.WorkerID != "backup-agent-"+host.ID {
			// An unclaimed failed attachment must be removable without touching the
			// foreign agent or its pre-binding configuration.
			_, readErr := r.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `test ! -e "$1" && test ! -L "$1"`, "pc-agent-unclaimed", binding}})
			if !exists && readErr == nil {
				return nil
			}
			return errors.New("refusing to delete another agent's configuration")
		}
	}
	if exists {
		var state struct{ Running bool }
		_ = json.Unmarshal(info["State"], &state)
		if state.Running {
			if _, err = r.runner.Docker(ctx, "stop", "--time", "30", r.name); err != nil {
				return err
			}
		}
		if _, err = r.runner.Docker(ctx, "rm", r.name); err != nil {
			return err
		}
	}
	_, err = r.runner.Run(ctx, ownerRemove(r.configPath(), r.upgradeMarkerPath(), binding))
	return err
}
