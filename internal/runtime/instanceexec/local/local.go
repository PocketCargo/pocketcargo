package localexec

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"

	"github.com/pocketcargo/pocketcargo/internal/defaults"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
)

type Executor struct {
	run func(context.Context, string) (string, error)
}

type StartInput struct {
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
	ContainerID string
	Tail        int
	Since       string
	Timestamps  bool
}

func NewRaw() *Executor {
	return &Executor{
		run: runLocalCommand,
	}
}

func (e *Executor) Start(ctx context.Context, input StartInput) error {
	if strings.TrimSpace(input.ContainerID) == "" {
		return nil
	}
	_, err := e.runCommand(ctx, dockerStartOrRunCommand(input))
	return err
}

func (e *Executor) Restart(ctx context.Context, containerID string) error {
	if strings.TrimSpace(containerID) == "" {
		return nil
	}
	_, err := e.runCommand(ctx, dockerRestartCommand(containerID))
	return err
}

func (e *Executor) Stop(ctx context.Context, containerID string) error {
	if strings.TrimSpace(containerID) == "" {
		return nil
	}
	_, err := e.runCommand(ctx, dockerStopCommand(containerID))
	return err
}

func (e *Executor) Destroy(ctx context.Context, containerID string) error {
	if strings.TrimSpace(containerID) == "" {
		return nil
	}
	_, err := e.runCommand(ctx, dockerDestroyCommand(containerID))
	return err
}

func (e *Executor) Logs(ctx context.Context, input LogsInput) (string, error) {
	if strings.TrimSpace(input.ContainerID) == "" {
		return "", nil
	}
	return e.runCommand(ctx, dockerLogsCommand(input))
}

func (e *Executor) runCommand(ctx context.Context, command string) (string, error) {
	run := e.run
	if run == nil {
		run = runLocalCommand
	}

	output, err := run(ctx, command)
	if err == nil {
		return output, nil
	}

	return output, fmt.Errorf("instance runtime local command failed: %s", shortOutput(err, output))
}

func runLocalCommand(ctx context.Context, command string) (string, error) {
	cmd := exec.CommandContext(ctx, "bash", "-lc", command)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	output := strings.TrimSpace(strings.Join([]string{stdout.String(), stderr.String()}, "\n"))
	return output, err
}

func shortOutput(err error, output string) string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return err.Error()
	}
	if len(trimmed) > 500 {
		trimmed = trimmed[:500]
	}
	return err.Error() + ": " + trimmed
}

func dockerStartCommand(containerID string) string {
	return "docker start " + shellQuote(containerID)
}

func dockerStartOrRunCommand(input StartInput) string {
	containerID := strings.TrimSpace(input.ContainerID)
	if containerID == "" {
		return ""
	}

	hostPort := input.HostPort
	if hostPort <= 0 {
		hostPort = 8090
	}

	image := strings.TrimSpace(input.Image)
	if image == "" {
		image = defaults.DefaultPocketBaseImage
	}

	// Mirror the SSH executor's per-resource mount selection. Empty pointers
	// fall back to the legacy shared dirs.
	paths := instanceruntime.ForInstance(input.InstanceID)
	hooksMount := paths.HooksDir
	migrationsMount := paths.MigrationsDir
	dataMount := paths.DataDir
	storageMount := paths.StorageDir
	if v := strings.TrimSpace(input.CurrentVersionID); v != "" {
		hooksMount = instanceruntime.VersionHooksDir(input.InstanceID, v)
		migrationsMount = instanceruntime.VersionMigrationsDir(input.InstanceID, v)
	}
	if g := strings.TrimSpace(input.CurrentGeneration); g != "" {
		dataMount = instanceruntime.GenerationDir(input.InstanceID, g)
	}
	if s := strings.TrimSpace(input.CurrentStorageSnapshot); s != "" {
		storageMount = instanceruntime.SnapshotStorageDir(input.InstanceID, s)
	}

	mkdirArgs := strings.Join([]string{
		shellQuote(hooksMount),
		shellQuote(migrationsMount),
		shellQuote(dataMount),
		shellQuote(storageMount),
	}, " ")

	// Mounts + port match the PocketCargo PocketBase image layout
	// (workdir=/, --dir=/pb_data, --hooksDir=/pb_hooks, PB listens on 8090).
	runArgs := []string{
		"docker run -d --name " + shellQuote(containerID),
		"--restart unless-stopped",
		"--label " + shellQuote("pc.instance_id="+strings.TrimSpace(input.InstanceID)),
		"--label " + shellQuote("pc.version_id="+strings.TrimSpace(input.CurrentVersionID)),
		"-v " + shellQuote(hooksMount+":/pb_hooks"),
		"-v " + shellQuote(migrationsMount+":/pb_migrations"),
		"-v " + shellQuote(dataMount+":/pb_data"),
		"-v " + shellQuote(storageMount+":/pb_data/storage"),
	}
	if strings.TrimSpace(input.Network) != "" {
		runArgs = append(runArgs, "--network "+shellQuote(strings.TrimSpace(input.Network)))
	}
	if len(input.Labels) > 0 {
		keys := make([]string, 0, len(input.Labels))
		for key := range input.Labels {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			runArgs = append(runArgs, "--label "+shellQuote(key+"="+input.Labels[key]))
		}
	}
	if v := strings.TrimSpace(input.CurrentVersionID); v != "" {
		envFile := instanceruntime.VersionEnvFile(input.InstanceID, v)
		runArgs = append(runArgs, "--env-file "+shellQuote(envFile))
	}
	runArgs = append(runArgs,
		"-p "+shellQuote(fmt.Sprintf("%d:8090", hostPort)),
		shellQuote(image),
		"--migrationsDir=/pb_migrations",
	)

	if len(input.Labels) > 0 {
		return "if docker inspect " + shellQuote(containerID) + " >/dev/null 2>&1; then docker rm -f " + shellQuote(containerID) + " >/dev/null 2>&1 || true; fi; " +
			"mkdir -p " + mkdirArgs + "; " +
			strings.Join(runArgs, " ")
	}
	return "if docker inspect " + shellQuote(containerID) + " >/dev/null 2>&1; then " +
		"docker start " + shellQuote(containerID) + "; " +
		"else " +
		"mkdir -p " + mkdirArgs + "; " +
		strings.Join(runArgs, " ") + "; " +
		"fi"
}

func dockerRestartCommand(containerID string) string {
	return "docker restart " + shellQuote(containerID)
}

func dockerStopCommand(containerID string) string {
	return "docker stop -t 30 " + shellQuote(containerID)
}

func dockerDestroyCommand(containerID string) string {
	return "docker rm -f " + shellQuote(containerID)
}

func dockerLogsCommand(input LogsInput) string {
	tail := input.Tail
	if tail <= 0 {
		tail = 200
	}

	parts := []string{
		"docker logs",
		"--tail",
		strconv.Itoa(tail),
	}
	if strings.TrimSpace(input.Since) != "" {
		parts = append(parts, "--since", shellQuote(strings.TrimSpace(input.Since)))
	}
	if input.Timestamps {
		parts = append(parts, "--timestamps")
	}
	parts = append(parts, shellQuote(input.ContainerID))
	return strings.Join(parts, " ")
}

func shellQuote(value string) string {
	return shellescape.Quote(value)
}
