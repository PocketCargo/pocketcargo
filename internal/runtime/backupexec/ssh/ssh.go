package sshexec

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"

	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"golang.org/x/crypto/ssh"
)

var (
	ErrMissingInstanceID = errors.New("instance id is required for backup")
	ErrMissingContainer  = errors.New("container id is required for backup")
	ErrMissingSSHHost    = errors.New("backup ssh runtime requires host ip")
	ErrMissingSSHAuth    = errors.New("backup ssh runtime requires ssh private key")
)

const (
	defaultSSHPort               = 22
	defaultConnectTimeoutSeconds = 10
	defaultCommandTimeout        = 6 * time.Minute
	defaultBackupRoot            = "/var/lib/pocketcargo/backups"
	defaultContainerPaths        = "/pb_data:/pb/pb_data"
)

type Config struct {
	Host               string
	Port               int
	User               string
	SSHKey             string
	HostKeyFingerprint string
}

type Result struct {
	StoragePath string
	FileSize    int64
}

type Executor struct {
	cfg Config
	run func(context.Context, sshCommandRequest) (string, error)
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

func (e *Executor) Create(ctx context.Context, instanceID string, containerID string) (Result, error) {
	if strings.TrimSpace(instanceID) == "" {
		return Result{}, ErrMissingInstanceID
	}
	if strings.TrimSpace(containerID) == "" {
		return Result{}, ErrMissingContainer
	}

	request, err := e.buildRequest(buildBackupCommand(instanceID, containerID))
	if err != nil {
		return Result{}, err
	}

	runner := e.run
	if runner == nil {
		runner = runSSHCommand
	}

	output, runErr := runner(ctx, request)
	if runErr != nil {
		return Result{}, fmt.Errorf("backup ssh command failed: %s", shortOutput(runErr, output))
	}
	return parseBackupOutput(output)
}

func buildBackupCommand(instanceID string, containerID string) string {
	return strings.Join([]string{
		"set -euo pipefail",
		"BACKUP_ROOT=" + shellQuote(defaultBackupRoot),
		"INSTANCE_ID=" + shellQuote(instanceID),
		"CONTAINER_ID=" + shellQuote(containerID),
		"DATA_PATHS=" + shellQuote(defaultContainerPaths),
		`TS="$(date -u +%Y%m%dT%H%M%SZ)"`,
		`OUT_DIR="${BACKUP_ROOT}/${INSTANCE_ID}"`,
		`mkdir -p "${OUT_DIR}"`,
		`TMP_DIR="$(mktemp -d)"`,
		`trap 'rm -rf "${TMP_DIR}"' EXIT`,
		`COPIED=0`,
		`IFS=':'`,
		`for p in ${DATA_PATHS}; do`,
		`  if [ -z "${p}" ]; then continue; fi`,
		`  if docker cp "${CONTAINER_ID}:${p}" "${TMP_DIR}/pb_data" >/dev/null 2>&1; then COPIED=1; break; fi`,
		`done`,
		`if [ "${COPIED}" != "1" ]; then echo "docker cp failed for configured data paths" >&2; exit 1; fi`,
		`OUT_FILE="${OUT_DIR}/${TS}.tgz"`,
		`tar -C "${TMP_DIR}" -czf "${OUT_FILE}" pb_data`,
		`SIZE="$(wc -c < "${OUT_FILE}" | tr -d '[:space:]')"`,
		`printf "%s|%s\n" "${OUT_FILE}" "${SIZE}"`,
	}, "\n")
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

	return sshCommandRequest{
		Endpoint:        net.JoinHostPort(host, strconv.Itoa(port)),
		User:            user,
		Command:         command,
		AuthMethod:      ssh.PublicKeys(signer),
		HostKeyCallback: sshkeys.TOFUCallback(e.cfg.HostKeyFingerprint, nil),
		ConnectTimeout:  defaultConnectTimeoutSeconds * time.Second,
		CommandTimeout:  defaultCommandTimeout,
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
		req.CommandTimeout = defaultCommandTimeout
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

func parseBackupOutput(output string) (Result, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return Result{}, errors.New("empty backup output")
	}

	lines := strings.Split(trimmed, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	parts := strings.SplitN(last, "|", 2)
	if len(parts) != 2 {
		return Result{}, fmt.Errorf("invalid backup output: %s", last)
	}

	path := strings.TrimSpace(parts[0])
	if path == "" {
		return Result{}, errors.New("backup path is empty")
	}
	size, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil || size < 0 {
		return Result{}, fmt.Errorf("invalid backup size: %s", strings.TrimSpace(parts[1]))
	}

	return Result{
		StoragePath: path,
		FileSize:    size,
	}, nil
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

func shellQuote(value string) string {
	return shellescape.Quote(value)
}
