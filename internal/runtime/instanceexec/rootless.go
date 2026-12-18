package instanceexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
)

var containerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

type rootlessExecutor struct {
	runner *hostruntime.Runner
	data   *dataio.Executor
	layout instanceruntime.Layout
}

type imageDetails struct {
	ID     string                `json:"Id"`
	Config struct{ User string } `json:"Config"`
}

type containerDetails struct {
	HostConfig struct {
		PortBindings map[string][]struct{ HostIp, HostPort string }
	}
	Image  string
	Config struct{ Labels map[string]string }
	Mounts []struct {
		Source, Destination string
		RW                  bool
	}
}

func newRootless(host *domain.Host) (Executor, error) {
	runner, err := hostruntime.New(host)
	if err != nil {
		return nil, err
	}
	data, err := dataio.New(host)
	if err != nil {
		return nil, err
	}
	layout, err := instanceruntime.LayoutForHost(host)
	if err != nil {
		return nil, err
	}
	return &rootlessExecutor{runner: runner, data: data, layout: layout}, nil
}

func validContainer(name string) error {
	if !containerNamePattern.MatchString(name) {
		return errors.New("invalid instance container name")
	}
	return nil
}

// Numeric UID:GID is explicit and independent of the image's passwd database.
// Named users and an unspecified nonzero user's primary group need the upcoming
// image ownership contract; reject them before changing any data.
func numericImageUser(value string) (uint32, uint32, error) {
	if value == "" || value == "0" || value == "root" || value == "root:root" {
		return 0, 0, nil
	}
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, 0, errors.New("rootless images currently require an explicit numeric USER uid:gid")
	}
	uid, errUID := strconv.ParseUint(parts[0], 10, 32)
	gid, errGID := strconv.ParseUint(parts[1], 10, 32)
	if errUID != nil || errGID != nil || uid == 4294967295 || gid == 4294967295 {
		return 0, 0, errors.New("rootless image USER must be numeric uid:gid")
	}
	return uint32(uid), uint32(gid), nil
}

func (e *rootlessExecutor) image(ctx context.Context, reference string) (imageDetails, error) {
	inspect := func() (hostruntime.Result, error) {
		return e.runner.Docker(ctx, "image", "inspect", "--format", "{{json .}}", reference)
	}
	result, err := inspect()
	if err != nil {
		if _, err = e.runner.Docker(ctx, "pull", reference); err != nil {
			return imageDetails{}, fmt.Errorf("prepare instance image: %w", err)
		}
		result, err = inspect()
	}
	if err != nil {
		return imageDetails{}, err
	}
	var image imageDetails
	if err = json.Unmarshal(result.Stdout, &image); err != nil {
		return imageDetails{}, errors.New("invalid instance image metadata")
	}
	if !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(image.ID) {
		return imageDetails{}, errors.New("instance image has no immutable image ID")
	}
	return image, nil
}

func (e *rootlessExecutor) paths(input OperationInput) (instanceruntime.Paths, error) {
	for _, id := range []string{input.InstanceID, input.CurrentVersionID, input.CurrentGeneration, input.CurrentStorageSnapshot} {
		if id != "" && (!containerNamePattern.MatchString(id) || id == "." || id == "..") {
			return instanceruntime.Paths{}, errors.New("invalid instance resource ID")
		}
	}
	if input.InstanceID == "" {
		return instanceruntime.Paths{}, errors.New("instance ID is required")
	}
	return e.layout.ForPointers(input.InstanceID, input.CurrentVersionID, input.CurrentGeneration, input.CurrentStorageSnapshot), nil
}

func (e *rootlessExecutor) Start(ctx context.Context, input OperationInput) error {
	if err := validContainer(input.ContainerID); err != nil {
		return err
	}
	paths, err := e.paths(input)
	if err != nil {
		return err
	}
	if input.HostPort < 1 || input.HostPort > 65535 {
		return errors.New("instance host port must be between 1 and 65535")
	}
	reference := resolveInstanceImage(input.Image)
	image, err := e.image(ctx, reference)
	if err != nil {
		return err
	}
	uid, gid, err := numericImageUser(image.Config.User)
	if err != nil {
		return err
	}
	mounts := map[string]string{"/pb_hooks": paths.HooksDir, "/pb_migrations": paths.MigrationsDir, "/pb_data": paths.DataDir, "/pb_data/storage": paths.StorageDir}
	existing, inspectErr := e.runner.Docker(ctx, "container", "inspect", "--format", "{{json .}}", input.ContainerID)
	if inspectErr == nil {
		var info containerDetails
		if err = json.Unmarshal(existing.Stdout, &info); err != nil {
			return errors.New("invalid existing instance container metadata")
		}
		expectedHash := strings.TrimSpace(input.Labels["pc.ingress_hash"])
		if expectedHash != strings.TrimSpace(info.Config.Labels["pc.ingress_hash"]) {
			if _, rmErr := e.runner.Docker(ctx, "rm", "--force", input.ContainerID); rmErr != nil {
				return fmt.Errorf("recreate instance container for ingress labels: %w", rmErr)
			}
		} else {
			if info.Image != image.ID || info.Config.Labels["pc.instance_id"] != input.InstanceID || info.Config.Labels["pc.runtime"] != "rootless" {
				return errors.New("existing container does not match this rootless instance image; prepare a new release")
			}
			if len(info.Mounts) != len(mounts) {
				return errors.New("existing container has unexpected mounts")
			}
			bindings := info.HostConfig.PortBindings["8090/tcp"]
			if len(bindings) == 0 || bindings[0].HostPort != strconv.Itoa(input.HostPort) {
				return errors.New("existing container uses a different host port; prepare a new release")
			}
			for destination, source := range mounts {
				matched := false
				for _, mount := range info.Mounts {
					if mount.Destination == destination && mount.Source == source && mount.RW == (destination != "/pb_hooks") {
						matched = true
					}
				}
				if !matched {
					return errors.New("existing container uses a different instance layout; prepare a new release")
				}
			}
			_, err = e.runner.Docker(ctx, "start", input.ContainerID)
			return err
		}
	}
	// Only active working pointers are prepared; recovery directories are not
	// traversed. The image's configured USER is never silently overridden.
	if err = e.data.PrepareWorkingData(ctx, paths.DataDir, paths.StorageDir, uid, gid); err != nil {
		return err
	}
	_, err = e.data.Run(ctx, `set -eu; mkdir -p "$1" "$2"; for p in "$1" "$2" "$3" "$4"; do test "$(readlink -f "$p")" = "$p"; done`, nil, paths.HooksDir, paths.MigrationsDir, paths.DataDir, paths.StorageDir)
	if err != nil {
		return err
	}
	if err = e.data.PrepareWorkingData(ctx, paths.MigrationsDir, paths.MigrationsDir, uid, gid); err != nil {
		return err
	}
	args := []string{"run", "-d", "--name", input.ContainerID, "--restart", "unless-stopped", "--label", "pc.instance_id=" + input.InstanceID, "--label", "pc.runtime=rootless", "--label", "pc.version_id=" + input.CurrentVersionID, "--cap-drop", "ALL", "--security-opt", "no-new-privileges"}
	if strings.TrimSpace(input.Network) != "" {
		args = append(args, "--network", strings.TrimSpace(input.Network))
	}
	if len(input.Labels) > 0 {
		keys := make([]string, 0, len(input.Labels))
		for key := range input.Labels {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			args = append(args, "--label", key+"="+input.Labels[key])
		}
	}
	for _, destination := range []string{"/pb_hooks", "/pb_migrations", "/pb_data", "/pb_data/storage"} {
		spec := "type=bind,src=" + mounts[destination] + ",dst=" + destination
		if destination == "/pb_hooks" {
			spec += ",readonly"
		}
		args = append(args, "--mount", spec)
	}
	if input.CurrentVersionID != "" {
		env := e.layout.VersionEnvFile(input.InstanceID, input.CurrentVersionID)
		// The owner must read --env-file on the host. Files materialized by the
		// helper are namespace UID 0, which maps to that owner, with mode 0600.
		args = append(args, "--env-file", env)
	}
	args = append(args, "--publish", fmt.Sprintf("%d:8090", input.HostPort), image.ID, "--migrationsDir=/pb_migrations")
	_, err = e.runner.Docker(ctx, args...)
	return err
}

func (e *rootlessExecutor) checkManaged(ctx context.Context, name, instanceID string) error {
	if err := validContainer(name); err != nil {
		return err
	}
	result, err := e.runner.Docker(ctx, "container", "inspect", "--format", "{{json .}}", name)
	if err != nil {
		return err
	}
	var info containerDetails
	if err = json.Unmarshal(result.Stdout, &info); err != nil {
		return errors.New("invalid instance container metadata")
	}
	if info.Config.Labels["pc.runtime"] != "rootless" || info.Config.Labels["pc.instance_id"] == "" || (instanceID != "" && info.Config.Labels["pc.instance_id"] != instanceID) {
		return errors.New("container is not managed by this rootless instance")
	}
	return nil
}

func (e *rootlessExecutor) Restart(ctx context.Context, input OperationInput) error {
	existing, inspectErr := e.runner.Docker(ctx, "container", "inspect", "--format", "{{json .}}", input.ContainerID)
	if inspectErr != nil {
		return e.Start(ctx, input)
	}
	var info containerDetails
	if err := json.Unmarshal(existing.Stdout, &info); err != nil {
		return errors.New("invalid existing instance container metadata")
	}
	expectedHash := strings.TrimSpace(input.Labels["pc.ingress_hash"])
	if expectedHash != strings.TrimSpace(info.Config.Labels["pc.ingress_hash"]) {
		if _, err := e.runner.Docker(ctx, "rm", "--force", input.ContainerID); err != nil {
			return fmt.Errorf("recreate instance container for ingress labels: %w", err)
		}
		return e.Start(ctx, input)
	}
	if err := e.checkManaged(ctx, input.ContainerID, input.InstanceID); err != nil {
		return err
	}
	_, err := e.runner.Docker(ctx, "restart", input.ContainerID)
	return err
}
func (e *rootlessExecutor) Stop(ctx context.Context, input OperationInput) error {
	if err := e.checkManaged(ctx, input.ContainerID, input.InstanceID); err != nil {
		return err
	}
	_, err := e.runner.Docker(ctx, "stop", "--time", "30", input.ContainerID)
	return err
}
func (e *rootlessExecutor) Destroy(ctx context.Context, input OperationInput) error {
	if err := validContainer(input.ContainerID); err != nil {
		return err
	}
	listed, err := e.runner.Docker(ctx, "ps", "--all", "--filter", "name=^/"+regexp.QuoteMeta(input.ContainerID)+"$", "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(listed.Stdout)) == "" {
		return nil
	}
	if err := e.checkManaged(ctx, input.ContainerID, input.InstanceID); err != nil {
		return err
	}
	_, err = e.runner.Docker(ctx, "rm", "--force", input.ContainerID)
	return err
}
func (e *rootlessExecutor) Logs(ctx context.Context, input LogsInput) (string, error) {
	if err := e.checkManaged(ctx, input.ContainerID, ""); err != nil {
		return "", err
	}
	tail := input.Tail
	if tail <= 0 {
		tail = 200
	}
	if tail > 10000 {
		tail = 10000
	}
	args := []string{"logs", "--tail", strconv.Itoa(tail)}
	if input.Since != "" {
		args = append(args, "--since", input.Since)
	}
	if input.Timestamps {
		args = append(args, "--timestamps")
	}
	args = append(args, input.ContainerID)
	result, err := e.runner.Docker(ctx, args...)
	// docker logs routes the application's stderr to CLI stderr. Keep it in the
	// requested log response, while normal Docker metadata remains stdout-only.
	return string(append(result.Stdout, result.Stderr...)), err
}
