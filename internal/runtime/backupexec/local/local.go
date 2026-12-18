package localexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

var (
	ErrMissingInstanceID = errors.New("instance id is required for backup")
	ErrMissingContainer  = errors.New("container id is required for backup")
)

const (
	defaultBackupRoot      = "./pb_backups"
	defaultContainerPaths  = "/pb_data:/pb/pb_data"
	defaultCommandTimeout  = 5 * time.Minute
	defaultCleanupOnFinish = "1"
)

type Executor struct {
	run func(context.Context, string) (string, error)
}

type Result struct {
	StoragePath string
	FileSize    int64
}

func NewRaw() *Executor {
	return &Executor{
		run: runLocalCommand,
	}
}

func (e *Executor) Create(ctx context.Context, instanceID string, containerID string) (Result, error) {
	if strings.TrimSpace(instanceID) == "" {
		return Result{}, ErrMissingInstanceID
	}
	if strings.TrimSpace(containerID) == "" {
		return Result{}, ErrMissingContainer
	}

	command := buildBackupCommand(instanceID, containerID)
	output, err := e.runCommand(ctx, command)
	if err != nil {
		return Result{}, err
	}
	return parseBackupOutput(output)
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

	return output, fmt.Errorf("backup local command failed: %s", shortOutput(err, output))
}

func buildBackupCommand(instanceID string, containerID string) string {
	backupRoot := strings.TrimSpace(settings.Get(settings.KeyBackupRoot))
	if backupRoot == "" {
		backupRoot = defaultBackupRoot
	}

	containerPaths := strings.TrimSpace(settings.Get(settings.KeyBackupContainerDataPaths))
	if containerPaths == "" {
		containerPaths = defaultContainerPaths
	}

	return strings.Join([]string{
		"set -euo pipefail",
		"BACKUP_ROOT=" + shellQuote(backupRoot),
		"INSTANCE_ID=" + shellQuote(instanceID),
		"CONTAINER_ID=" + shellQuote(containerID),
		"DATA_PATHS=" + shellQuote(containerPaths),
		`TS="$(date -u +%Y%m%dT%H%M%SZ)"`,
		`OUT_DIR="${BACKUP_ROOT}/${INSTANCE_ID}"`,
		`mkdir -p "${OUT_DIR}"`,
		`TMP_DIR="$(mktemp -d)"`,
		`cleanup(){ if [ ` + defaultCleanupOnFinish + ` = "1" ]; then rm -rf "${TMP_DIR}"; fi; }`,
		`trap cleanup EXIT`,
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

func runLocalCommand(ctx context.Context, command string) (string, error) {
	cmdCtx := ctx
	if cmdCtx == nil {
		timeoutCtx, cancel := context.WithTimeout(context.Background(), defaultCommandTimeout)
		defer cancel()
		cmdCtx = timeoutCtx
	}

	cmd := exec.CommandContext(cmdCtx, "bash", "-lc", command)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	output := strings.TrimSpace(strings.Join([]string{stdout.String(), stderr.String()}, "\n"))
	return output, err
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
