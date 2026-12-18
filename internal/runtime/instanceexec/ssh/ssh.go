package sshexec

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"

	"github.com/pocketcargo/pocketcargo/internal/defaults"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"golang.org/x/crypto/ssh"
)

const (
	defaultSSHPort               = 22
	defaultConnectTimeoutSeconds = 10
	defaultCommandTimeoutSeconds = 90
)

var (
	ErrMissingSSHHost = errors.New("instance ssh runtime requires host ip")
	ErrMissingSSHAuth = errors.New("instance ssh runtime requires ssh private key")
)

type Config struct {
	Host               string
	Port               int
	User               string
	SSHKey             string
	HostKeyFingerprint string
}

type Executor struct {
	cfg Config
	run func(context.Context, sshCommandRequest) (string, error)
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

type sshCommandRequest struct {
	Endpoint        string
	User            string
	Command         string
	AuthMethod      ssh.AuthMethod
	HostKeyCallback ssh.HostKeyCallback
	ConnectTimeout  time.Duration
	CommandTimeout  time.Duration
}

func NewRaw(cfg Config) *Executor {
	return &Executor{
		cfg: cfg,
		run: runSSHCommand,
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
	request, err := e.buildRequest(command)
	if err != nil {
		return "", err
	}

	runner := e.run
	if runner == nil {
		runner = runSSHCommand
	}

	output, runErr := runner(ctx, request)
	if runErr == nil {
		return output, nil
	}

	return output, fmt.Errorf("instance runtime ssh command failed: %s", shortOutput(runErr, output))
}

func (e *Executor) buildRequest(command string) (sshCommandRequest, error) {
	host := strings.TrimSpace(e.cfg.Host)
	if host == "" {
		return sshCommandRequest{}, ErrMissingSSHHost
	}

	user := strings.TrimSpace(e.cfg.User)
	if user == "" {
		user = "pcops"
	}

	key := strings.TrimSpace(e.cfg.SSHKey)
	if key == "" {
		return sshCommandRequest{}, ErrMissingSSHAuth
	}
	signer, err := ssh.ParsePrivateKey([]byte(key))
	if err != nil {
		return sshCommandRequest{}, fmt.Errorf("parse ssh private key: %w", err)
	}

	port := e.cfg.Port
	if port <= 0 {
		port = defaultSSHPort
	}
	endpoint := net.JoinHostPort(host, strconv.Itoa(port))

	return sshCommandRequest{
		Endpoint:        endpoint,
		User:            user,
		Command:         command,
		AuthMethod:      ssh.PublicKeys(signer),
		HostKeyCallback: sshkeys.TOFUCallback(e.cfg.HostKeyFingerprint, nil),
		ConnectTimeout:  settingDurationSeconds(settings.KeyInstanceSSHConnectTimeout, defaultConnectTimeoutSeconds),
		CommandTimeout:  settingDurationSeconds(settings.KeyInstanceSSHCommandTimeout, defaultCommandTimeoutSeconds),
	}, nil
}

func runSSHCommand(ctx context.Context, req sshCommandRequest) (string, error) {
	if req.Endpoint == "" {
		return "", errors.New("missing ssh endpoint")
	}
	if req.User == "" {
		return "", errors.New("missing ssh user")
	}
	if req.AuthMethod == nil {
		return "", errors.New("missing ssh auth method")
	}
	if req.HostKeyCallback == nil {
		return "", errors.New("missing ssh host key callback (use sshkeys.TOFUCallback)")
	}
	if req.ConnectTimeout <= 0 {
		req.ConnectTimeout = defaultConnectTimeoutSeconds * time.Second
	}
	if req.CommandTimeout <= 0 {
		req.CommandTimeout = defaultCommandTimeoutSeconds * time.Second
	}

	dialer := net.Dialer{Timeout: req.ConnectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", req.Endpoint)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	clientConfig := &ssh.ClientConfig{
		User:            req.User,
		Auth:            []ssh.AuthMethod{req.AuthMethod},
		HostKeyCallback: req.HostKeyCallback,
		Timeout:         req.ConnectTimeout,
	}

	clientConn, chans, reqs, err := ssh.NewClientConn(conn, req.Endpoint, clientConfig)
	if err != nil {
		return "", err
	}

	client := ssh.NewClient(clientConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	type commandResult struct {
		out string
		err error
	}

	done := make(chan commandResult, 1)
	go func() {
		out, runErr := session.CombinedOutput(req.Command)
		done <- commandResult{out: string(out), err: runErr}
	}()

	timer := time.NewTimer(req.CommandTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		_ = client.Close()
		return "", ctx.Err()
	case <-timer.C:
		_ = client.Close()
		return "", fmt.Errorf("ssh command timeout after %s", req.CommandTimeout)
	case result := <-done:
		output := strings.TrimSpace(result.out)
		if result.err != nil {
			return output, result.err
		}
		return output, nil
	}
}

func settingDurationSeconds(key string, fallbackSeconds int) time.Duration {
	value := settings.Int(key)
	if value <= 0 {
		return time.Duration(fallbackSeconds) * time.Second
	}
	return time.Duration(value) * time.Second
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

	// Per-resource mount paths derived from the instance's current pointers.
	// Empty pointers fall back to the legacy shared dirs so existing flows
	// (initial bootstrap, restore, etc. that haven't populated these yet)
	// keep working.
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

	// Mount paths target the PocketCargo PocketBase image layout
	// (entrypoint: --dir=/pb_data --hooksDir=/pb_hooks; pb_migrations is
	// passed as a serve arg via the image CMD override below). PocketBase
	// itself listens on 8090 by default in this image.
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
		// Image entrypoint appends extra args after DEFAULT_SERVE_ARGS;
		// point migrations at the mounted dir (default is unset, so the
		// image otherwise ignores pb_migrations/*).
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
