package hostsetup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

const ManifestName = "runtime.json"

type Bundle struct{ DockerArchive, DockerSHA256, RootlessArchive, RootlessSHA256 string }

func Probe(ctx context.Context, host *domain.Host, toolsImage string) (hostruntime.Report, error) {
	report, err := hostruntime.Probe(ctx, host)
	if err != nil || !report.RuntimeAvailable {
		return report, err
	}
	if toolsImage == "" {
		copy := *host
		copy.RuntimeProfile = report.Profile
		copy.SSHKeyFingerprint = report.Fingerprint
		runner, err := hostruntime.New(&copy)
		if err != nil {
			return report, err
		}
		result, readErr := runner.Run(ctx, hostruntime.Command{Program: "/bin/cat", Args: []string{filepath.Join(report.Profile.ConfigRoot, ManifestName)}})
		if readErr == nil {
			var manifest domain.HostRuntimeProfile
			if json.Unmarshal(result.Stdout, &manifest) != nil || hostruntime.Validate(&manifest) != nil || manifest.OwnerUID != report.Profile.OwnerUID || manifest.HomeDir != report.Profile.HomeDir || manifest.DockerSocket != report.Profile.DockerSocket {
				return report, errors.New("installed runtime manifest does not match the probed account")
			}
			toolsImage = manifest.ToolsImage
		}
	}
	if toolsImage != "" {
		if err := dataio.ValidateToolsImage(toolsImage); err != nil {
			return report, err
		}
	}
	report.Profile.ToolsImage = toolsImage
	return report, nil
}

// Initialize runs only as the runtime owner. Existing working daemons are
// inspected and reused; cold setup requires explicitly checksum-pinned bundles.
func Initialize(ctx context.Context, bundle Bundle, toolsImage string) (hostruntime.Report, error) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return hostruntime.Report{}, errors.New("run host init on Linux as the ordinary runtime account")
	}
	host := &domain.Host{AccessMode: domain.AccessModeLocal}
	report, err := Probe(ctx, host, toolsImage)
	if err == nil && report.RuntimeAvailable {
		return writeManifest(report)
	}
	if bundle.DockerArchive == "" || bundle.RootlessArchive == "" {
		return report, errors.New("runtime is not ready; complete host install, then provide Docker and rootless archives with SHA256 checksums")
	}
	for _, check := range report.Checks {
		if (check.Name == "ordinary_owner" || check.Name == "dedicated_account" || check.Name == "no_rootful_socket_access") && !check.OK {
			return report, errors.New("host init requires a dedicated ordinary account")
		}
	}
	owner, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return report, err
	}
	home := owner.HomeDir
	if !filepath.IsAbs(home) || home == "/" || home == "/root" {
		return report, errors.New("invalid runtime owner home")
	}
	if err = canonicalParents(home); err != nil {
		return report, err
	}
	bin := filepath.Join(home, "bin")
	if _, err = os.Lstat(filepath.Join(bin, "docker")); !os.IsNotExist(err) {
		return report, errors.New("existing Docker CLI is not ready; repair it explicitly instead of overwriting it")
	}
	if _, err = os.Stat(filepath.Join("/run/user", fmt.Sprint(os.Geteuid()), "bus")); err != nil {
		return report, errors.New("administrator must enable the user manager and linger before initialization")
	}
	for _, binary := range []string{"/usr/bin/rootlesskit", "/usr/bin/newuidmap", "/usr/bin/newgidmap"} {
		if info, err := os.Stat(binary); err != nil || info.Mode()&0111 == 0 {
			return report, errors.New("administrator preparation is incomplete")
		}
	}
	if toolsImage != "" {
		if err = dataio.ValidateToolsImage(toolsImage); err != nil {
			return report, err
		}
	}
	staging, err := os.MkdirTemp(filepath.Join(home), ".pc-runtime-*")
	if err != nil {
		return report, err
	}
	defer os.RemoveAll(staging)
	for _, item := range []struct{ file, checksum string }{{bundle.DockerArchive, bundle.DockerSHA256}, {bundle.RootlessArchive, bundle.RootlessSHA256}} {
		if err = extractBundle(item.file, item.checksum, staging); err != nil {
			return report, err
		}
	}
	for _, name := range []string{"docker", "dockerd", "dockerd-rootless.sh", "dockerd-rootless-setuptool.sh"} {
		if info, err := os.Stat(filepath.Join(staging, name)); err != nil || info.Mode()&0111 == 0 {
			return report, fmt.Errorf("bundle missing executable %s", name)
		}
	}
	digest := sha256.Sum256([]byte(bundle.DockerSHA256 + bundle.RootlessSHA256))
	target := filepath.Join(home, ".local/lib/pocketcargo/docker", hex.EncodeToString(digest[:8]), "bin")
	if err = canonicalParents(target); err != nil {
		return report, err
	}
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return report, err
	}
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		return report, errors.New("managed bundle directory already exists; inspect the previous incomplete initialization")
	}
	if err = os.Rename(staging, target); err != nil {
		return report, err
	}
	if err = canonicalParents(bin); err != nil {
		return report, err
	}
	if err = os.MkdirAll(bin, 0700); err != nil {
		return report, err
	}
	if err = os.Symlink(filepath.Join(target, "docker"), filepath.Join(bin, "docker")); err != nil {
		return report, err
	}
	command := exec.CommandContext(ctx, filepath.Join(target, "dockerd-rootless-setuptool.sh"), "install")
	env := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "PATH", "HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_CONFIG":
			continue
		}
		env = append(env, entry)
	}
	runtimeDir := fmt.Sprintf("/run/user/%d", os.Geteuid())
	command.Env = append(env, "HOME="+home, "PATH="+target+":/usr/bin:/bin:/usr/sbin:/sbin", "XDG_RUNTIME_DIR="+runtimeDir, "DBUS_SESSION_BUS_ADDRESS=unix:path="+runtimeDir+"/bus")
	if output, err := command.CombinedOutput(); err != nil {
		return report, fmt.Errorf("ordinary-user Docker initialization failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	report, err = Probe(ctx, host, toolsImage)
	if err != nil {
		return report, err
	}
	if !report.RuntimeAvailable {
		return report, errors.New("initialized Docker did not pass runtime diagnostics")
	}
	return writeManifest(report)
}

func canonicalParents(target string) error {
	for current := target; current != "/" && current != "."; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("runtime paths must not contain symlinks")
		}
	}
	return nil
}

func writeManifest(report hostruntime.Report) (hostruntime.Report, error) {
	root := report.Profile.ConfigRoot
	if err := canonicalParents(root); err != nil {
		return report, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return report, err
	}
	payload, err := json.MarshalIndent(report.Profile, "", "  ")
	if err != nil {
		return report, err
	}
	file, err := os.CreateTemp(root, ".runtime-*")
	if err != nil {
		return report, err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(append(payload, '\n')); err != nil {
		file.Close()
		return report, err
	}
	if err = file.Close(); err != nil {
		return report, err
	}
	return report, os.Rename(file.Name(), filepath.Join(root, ManifestName))
}

func extractBundle(filename, checksum, target string) error {
	if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(checksum) {
		return errors.New("each Docker bundle requires a SHA256 checksum")
	}
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != checksum {
		return errors.New("Docker bundle checksum mismatch")
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer compressed.Close()
	archive := tar.NewReader(compressed)
	var total int64
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		parts := strings.Split(strings.TrimSuffix(header.Name, "/"), "/")
		if len(parts) == 1 && header.Typeflag == tar.TypeDir {
			continue
		}
		if len(parts) != 2 || parts[0] != "docker" && parts[0] != "docker-rootless-extras" || !regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`).MatchString(parts[1]) || parts[1] == "." || parts[1] == ".." || header.Typeflag != tar.TypeReg {
			return errors.New("unsupported Docker archive entry")
		}
		// Use Ubuntu's AppArmor-profiled rootlesskit, never the bundled copy.
		if parts[1] == "rootlesskit" || parts[1] == "rootlesskit-docker-proxy" {
			continue
		}
		total += header.Size
		if header.Size < 0 || total > 512<<20 {
			return errors.New("Docker bundle exceeds the extraction limit")
		}
		destination, err := os.OpenFile(filepath.Join(target, parts[1]), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(destination, archive)
		closeErr := destination.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
}
