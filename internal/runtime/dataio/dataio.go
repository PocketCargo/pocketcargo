// Package dataio executes filesystem operations inside the host's rootless UID
// mapping. Helpers see only the managed instance root, never a Docker socket.
package dataio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/pocketbase/pocketbase/tools/security"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

var imageDigest = regexp.MustCompile(`^(?:[a-zA-Z0-9][a-zA-Z0-9._:/-]*@)?sha256:[a-f0-9]{64}$`)

type Executor struct {
	runner  *hostruntime.Runner
	profile domain.HostRuntimeProfile
}

func New(host *domain.Host) (*Executor, error) {
	runner, err := hostruntime.New(host)
	if err != nil {
		return nil, err
	}
	if !hostruntime.IsRootless(host) {
		return nil, errors.New("mapped data operations require a rootless profile")
	}
	if err := ValidateToolsImage(host.RuntimeProfile.ToolsImage); err != nil {
		return nil, err
	}
	return &Executor{runner: runner, profile: *host.RuntimeProfile}, nil
}

func (e *Executor) CheckPath(target string) error {
	if !path.IsAbs(target) || path.Clean(target) != target || strings.ContainsAny(target, "\x00\r\n") || !strings.HasPrefix(target, e.profile.InstanceRoot+"/") {
		return errors.New("data path must be inside the host instance root")
	}
	return nil
}

func (e *Executor) prepareRoot(ctx context.Context) error {
	p := e.profile
	// An existing root must resolve to exactly the trusted profile path and be
	// owned by the runtime account. Do not alter permissions on existing trees.
	_, err := e.runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; p="$1"; while test "$p" != /; do test ! -L "$p"; p=$(dirname "$p"); done; mkdir -p "$1"; test "$(readlink -f "$1")" = "$1"; test "$(stat -c %u "$1")" = "$2"`, "pc-data-root", p.InstanceRoot, strconv.Itoa(p.OwnerUID)}})
	return err
}

func (e *Executor) command(name, script string, stdin io.Reader, args ...string) hostruntime.Command {
	p := e.profile
	dockerArgs := []string{"--host", "unix://" + p.DockerSocket, "run", "--name", name, "--label", "pc.runtime=data-helper", "--label", "pc.data_root=" + p.InstanceRoot, "--rm", "--network", "none", "--user", "0:0", "--cap-drop", "ALL", "--cap-add", "DAC_OVERRIDE", "--cap-add", "CHOWN", "--cap-add", "FOWNER", "--security-opt", "no-new-privileges", "--read-only", "--tmpfs", "/tmp:rw,nosuid,nodev,size=64m", "--mount", "type=bind,src=" + p.InstanceRoot + ",dst=" + p.InstanceRoot, "--entrypoint", "/bin/sh"}
	if stdin != nil {
		dockerArgs = append(dockerArgs, "--interactive")
	}
	dockerArgs = append(dockerArgs, p.ToolsImage, "-c", script, "pc-data")
	dockerArgs = append(dockerArgs, args...)
	return hostruntime.Command{Program: p.DockerBinary, Args: dockerArgs, Stdin: stdin}
}

// Run is for trusted application-generated filesystem scripts. Docker/host
// lifecycle commands belong on Runner, not inside the helper container.
func (e *Executor) Run(ctx context.Context, script string, stdin io.Reader, args ...string) (hostruntime.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := e.prepareRoot(ctx); err != nil {
		return hostruntime.Result{}, fmt.Errorf("prepare mapped data root: %w", err)
	}
	name := "pc-data-" + security.RandomString(15)
	result, err := e.runner.Run(ctx, e.command(name, script, stdin, args...))
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = e.runner.Docker(cleanupCtx, "rm", "--force", name)
		return result, fmt.Errorf("mapped data operation: %w", err)
	}
	return result, nil
}

func (e *Executor) WriteFile(ctx context.Context, target string, content []byte, mode uint32) error {
	if err := e.CheckPath(target); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0644
	}
	if mode&^0777 != 0 {
		return errors.New("unsupported data file mode")
	}
	script := `set -eu
parent=$(dirname "$1")
mkdir -p "$parent"
tmp=$(mktemp "$parent/.pc-write-XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
chmod "$2" "$tmp"
mv -f "$tmp" "$1"
`
	_, err := e.Run(ctx, script, bytes.NewReader(content), target, fmt.Sprintf("%04o", mode))
	return err
}

// PrepareWorkingData changes only the active working directories selected by
// the caller. It must never be used on release recovery points.
func (e *Executor) PrepareWorkingData(ctx context.Context, dataDir, storageDir string, uid, gid uint32) error {
	for _, dir := range []string{dataDir, storageDir} {
		if err := e.CheckPath(dir); err != nil {
			return err
		}
	}
	script := `set -eu
mkdir -p "$1" "$2"
for p in "$1" "$2"; do test "$(readlink -f "$p")" = "$p"; done
# find does not follow symlinks, and chown -h changes links themselves.
find "$1" "$2" -xdev -exec chown -h "$3" '{}' +
`
	_, err := e.Run(ctx, script, nil, dataDir, storageDir, fmt.Sprintf("%d:%d", uid, gid))
	return err
}

func ValidateToolsImage(reference string) error {
	if !imageDigest.MatchString(reference) {
		return errors.New("runtime tools image must be pinned by sha256 digest")
	}
	return nil
}
