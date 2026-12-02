package hostsetup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

// InitializeRelease selects assets only for an unconfigured host. Repeating init
// keeps a saved tools digest even when the controller binary has been upgraded.
func InitializeRelease(ctx context.Context, options releaseassets.Options, explicit bool) (hostruntime.Report, error) {
	var report hostruntime.Report
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Geteuid() == 0 {
		return report, errors.New("automatic host init requires Linux amd64 and an ordinary runtime account")
	}
	saved, err := installedProfile()
	if err != nil {
		return report, err
	}
	host := &domain.Host{AccessMode: domain.AccessModeLocal}
	report, err = Probe(ctx, host, "")
	if err != nil {
		return report, err
	}
	if report.RuntimeAvailable && report.Profile != nil && report.Profile.ToolsImage != "" && !explicit {
		if err = ensureLocalTools(ctx, report, nil); err != nil {
			return report, err
		}
		return writeManifest(report)
	}
	if !report.RuntimeAvailable && saved != nil && saved.ToolsImage != "" && !explicit {
		return report, errors.New("saved runtime is not ready; repair using its original release before changing installation assets")
	}
	if report.RuntimeAvailable && saved == nil && report.Profile != nil {
		if _, err := os.Lstat(filepath.Join(report.Profile.ConfigRoot, "host-binding")); err == nil {
			return report, errors.New("runtime is claimed; restore its installation manifest before initializing")
		}
	}
	manifest, err := options.Read(ctx)
	if err != nil {
		return report, err
	}
	if saved != nil && saved.ToolsImage != "" && saved.ToolsImage != manifest.ToolsImage {
		return report, errors.New("runtime already pins a different tools image; host init does not upgrade attached agents")
	}
	var bundle Bundle
	var archive *domain.BootstrapArtifact
	if !report.RuntimeAvailable {
		docker, err := options.Download(ctx, manifest.Docker)
		if err != nil {
			return report, err
		}
		rootless, err := options.Download(ctx, manifest.Rootless)
		if err != nil {
			return report, err
		}
		bundle = Bundle{DockerArchive: docker, DockerSHA256: manifest.Docker.SHA256, RootlessArchive: rootless, RootlessSHA256: manifest.Rootless.SHA256}
	}
	if manifest.ToolsArchive != nil {
		file, err := options.Download(ctx, *manifest.ToolsArchive)
		if err != nil {
			return report, err
		}
		archive = &domain.BootstrapArtifact{Path: file, SHA256: manifest.ToolsArchive.SHA256, URL: manifest.ToolsArchive.URL}
	}
	report, err = Initialize(ctx, bundle, manifest.ToolsImage)
	if err != nil {
		return report, err
	}
	if err = ensureLocalTools(ctx, report, archive); err != nil {
		return report, err
	}
	return report, nil
}

func ensureLocalTools(ctx context.Context, report hostruntime.Report, archive *domain.BootstrapArtifact) error {
	runner, err := hostruntime.New(&domain.Host{AccessMode: domain.AccessModeLocal, RuntimeProfile: report.Profile})
	if err != nil {
		return err
	}
	image := report.Profile.ToolsImage
	if _, err = runner.Docker(ctx, "image", "inspect", image); err == nil {
		return nil
	}
	if archive != nil {
		if err = checkArtifact(ctx, *archive); err != nil {
			return err
		}
		_, err = runner.Docker(ctx, "load", "--input", archive.Path)
	} else {
		if !strings.Contains(image, "@sha256:") {
			return errors.New("saved local tools image is unavailable; rerun with its checksum-pinned release manifest/archive")
		}
		_, err = runner.Docker(ctx, "pull", image)
	}
	if err != nil {
		return errors.New("cannot prepare the pinned tools image; anonymous registry access or its verified archive is required")
	}
	if _, err = runner.Docker(ctx, "image", "inspect", image); err != nil {
		return errors.New("tools archive does not contain the manifest's pinned image")
	}
	return nil
}

func installedProfile() (*domain.HostRuntimeProfile, error) {
	owner, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return nil, err
	}
	root := filepath.Join(owner.HomeDir, ".config/pocketcargo")
	if err = canonicalParents(root); err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(filepath.Join(root, ManifestName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var profile domain.HostRuntimeProfile
	if json.Unmarshal(payload, &profile) != nil || hostruntime.Validate(&profile) != nil || profile.OwnerUID != os.Geteuid() || profile.HomeDir != owner.HomeDir || profile.ConfigRoot != root {
		return nil, errors.New("saved local runtime manifest does not match its owner")
	}
	return &profile, nil
}
