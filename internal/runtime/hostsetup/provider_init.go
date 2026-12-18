package hostsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

// InitializeProvider never connects as root. First-boot cloud-init has already
// performed administrator preparation; all uploads and Docker operations belong
// to the dedicated account. The caller must persist the fingerprint obtained by
// WaitProviderSSH before starting initialization.
func InitializeProvider(ctx context.Context, host *domain.Host) (hostruntime.Report, error) {
	var report hostruntime.Report
	if host == nil || host.SetupMode != domain.HostSetupProviderRootless || host.Provider != "digitalocean" || host.AccessMode != domain.AccessModeSSH {
		return report, errors.New("rootless provider initialization requires an explicit DigitalOcean SSH host")
	}
	spec := host.ProviderBootstrap
	if err := ValidateProviderSpec(spec); err != nil {
		return report, err
	}
	if host.SSHUser != spec.Owner || host.SSHPassword != "" {
		return report, errors.New("provider bootstrap only accepts its ordinary-owner SSH key")
	}
	if !strings.HasPrefix(host.SSHKeyFingerprint, "SHA256:") {
		return report, errors.New("persist the provider SSH fingerprint before initialization")
	}
	copyHost := *host
	copyHost.RuntimeProfile = nil
	runner, err := hostruntime.New(&copyHost)
	if err != nil {
		return report, err
	}
	report, err = Probe(ctx, host, spec.ToolsImage)
	if err != nil {
		return report, err
	}
	for _, check := range report.Checks {
		if (check.Name == "ordinary_owner" || check.Name == "dedicated_account" || check.Name == "no_rootful_socket_access") && !check.OK {
			return report, errors.New("provider runtime owner must be an unprivileged dedicated account")
		}
	}
	var stage string
	defer func() {
		if stage != "" {
			cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = runner.Run(cleanup, hostruntime.Command{Program: "/bin/rm", Args: []string{"-rf", "--", stage}})
		}
	}()
	ensureStage := func() error {
		if stage != "" {
			return nil
		}
		result, err := runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; test "$(id -u)" -gt 0; test "$(id -un)" = "$1"; test "$(uname -m)" = x86_64; home=$(getent passwd "$(id -u)" | cut -d: -f6); test "$home" != /; test "$(readlink -f "$home")" = "$home"; test "$(stat -c %u "$home")" = "$(id -u)"; umask 077; mktemp -d "$home/.pc-bootstrap.XXXXXXXX"`, "pc-bootstrap-stage", spec.Owner}})
		if err != nil {
			return errors.New("cannot prepare ordinary-user bootstrap staging directory")
		}
		stage = strings.TrimSpace(string(result.Stdout))
		if !path.IsAbs(stage) || path.Clean(stage) != stage || strings.ContainsAny(stage, "\x00\r\n,: ") || !strings.HasPrefix(path.Base(stage), ".pc-bootstrap.") {
			stage = ""
			return errors.New("invalid bootstrap staging path")
		}
		return nil
	}
	upload := func(artifact domain.BootstrapArtifact, name string) error {
		if err := checkArtifact(ctx, artifact); err != nil {
			return err
		}
		if err := ensureStage(); err != nil {
			return err
		}
		file, err := os.Open(artifact.Path)
		if err != nil {
			return errors.New("cannot open bootstrap asset")
		}
		defer file.Close()
		_, err = runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; set -C; cat > "$1"; actual=$(sha256sum "$1"); test "${actual%% *}" = "$2"`, "pc-bootstrap-upload", path.Join(stage, name), artifact.SHA256}, Stdin: file, Timeout: 20 * time.Minute})
		if err != nil {
			return fmt.Errorf("upload/checksum bootstrap asset %s failed", name)
		}
		return nil
	}
	if !report.RuntimeAvailable {
		for _, item := range []struct {
			asset domain.BootstrapArtifact
			name  string
		}{{spec.Binary, "pocketcargo"}, {spec.Docker, "docker.tgz"}, {spec.Rootless, "rootless.tgz"}} {
			if err = upload(item.asset, item.name); err != nil {
				return report, err
			}
		}
		if _, err = runner.Run(ctx, hostruntime.Command{Program: "/bin/chmod", Args: []string{"700", path.Join(stage, "pocketcargo")}}); err != nil {
			return report, err
		}
		_, err = runner.Run(ctx, hostruntime.Command{Program: path.Join(stage, "pocketcargo"), Args: []string{"host", "init", "--docker-archive", path.Join(stage, "docker.tgz"), "--docker-sha256", spec.Docker.SHA256, "--rootless-archive", path.Join(stage, "rootless.tgz"), "--rootless-sha256", spec.Rootless.SHA256, "--tools-image", spec.ToolsImage}, Timeout: 20 * time.Minute})
		if err != nil {
			return report, errors.New("ordinary-user host init failed; inspect the owner Docker service and incomplete installation before retrying")
		}
		report, err = Probe(ctx, host, spec.ToolsImage)
		if err != nil {
			return report, err
		}
	}
	if !report.RuntimeAvailable || report.Profile == nil {
		return report, errors.New("provider runtime failed rootless diagnostics")
	}
	copyHost = *host
	copyHost.RuntimeProfile = report.Profile
	docker, err := hostruntime.New(&copyHost)
	if err != nil {
		return report, err
	}
	_, err = docker.Docker(ctx, "image", "inspect", spec.ToolsImage)
	if err != nil {
		if spec.ToolsArchive != nil {
			if err = upload(*spec.ToolsArchive, "tools.tar"); err != nil {
				return report, err
			}
			_, err = docker.Docker(ctx, "load", "--input", path.Join(stage, "tools.tar"))
		} else {
			_, err = docker.Docker(ctx, "pull", spec.ToolsImage)
		}
		if err != nil {
			return report, errors.New("cannot prepare the pinned rootless tools image")
		}
	}
	if _, err = docker.Docker(ctx, "image", "inspect", spec.ToolsImage); err != nil {
		return report, errors.New("tools archive does not contain the pinned tools image")
	}
	return report, nil
}

// WaitProviderSSH performs no installation. Its fingerprint must be persisted
// before InitializeProvider can upload or execute anything.
func WaitProviderSSH(ctx context.Context, host *domain.Host) (string, error) {
	if host == nil || host.SetupMode != domain.HostSetupProviderRootless || host.SSHUser == "root" || host.SSHPassword != "" {
		return "", errors.New("provider readiness requires its ordinary-owner key")
	}
	copyHost := *host
	copyHost.RuntimeProfile = nil
	runner, err := hostruntime.New(&copyHost)
	if err != nil {
		return "", err
	}
	readyTimeout := 20 * time.Minute
	if value := settings.Int(settings.KeyReleaseProviderReadyTimeoutSec); value >= 1 && value <= 3600 {
		readyTimeout = time.Duration(value) * time.Second
	}
	ready, cancel := context.WithTimeout(ctx, readyTimeout)
	for {
		_, err = runner.Run(ready, hostruntime.Command{Program: "/usr/bin/true", Timeout: 15 * time.Second})
		if err == nil {
			break
		}
		select {
		case <-ready.Done():
			cancel()
			return runner.Fingerprint(), errors.New("runtime-owner SSH not ready; inspect first-boot cloud-init before retrying")
		case <-time.After(5 * time.Second):
		}
	}
	cancel()
	return runner.Fingerprint(), nil
}
