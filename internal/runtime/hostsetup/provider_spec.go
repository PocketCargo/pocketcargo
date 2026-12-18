package hostsetup

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

const ProviderManifestEnv = "POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST"

func LoadProviderSpec(ctx context.Context) (*domain.ProviderBootstrapSpec, error) {
	filename := strings.TrimSpace(settings.Get(settings.KeyReleaseProviderBootstrapSpec))
	if filename == "" {
		options := releaseassets.FromEnvironment(buildinfo.Version)
		resolved, err := options.Resolve(ctx, true)
		if err != nil {
			return nil, err
		}
		owner := strings.TrimSpace(settings.Get(settings.KeyRuntimeOwner))
		if owner == "" {
			owner = "pcops"
		}
		spec := resolved.Manifest.Spec(resolved.Binary, resolved.Docker, resolved.Rootless, resolved.ToolsArchive, owner)
		if err = CheckProviderAssets(ctx, spec); err != nil {
			return nil, err
		}
		return spec, nil
	}
	if !filepath.IsAbs(filename) {
		return nil, fmt.Errorf("configure %s with an absolute manifest path before provisioning", ProviderManifestEnv)
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, errors.New("cannot read provider bootstrap manifest")
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 32769))
	decoder.DisallowUnknownFields()
	var spec domain.ProviderBootstrapSpec
	if err = decoder.Decode(&spec); err != nil {
		return nil, errors.New("invalid provider bootstrap manifest")
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("provider bootstrap manifest must contain one JSON object")
	}
	if spec.Owner == "" {
		spec.Owner = "pcops"
	}
	for _, artifact := range specArtifacts(&spec) {
		if artifact.Path != "" && !filepath.IsAbs(artifact.Path) {
			artifact.Path = filepath.Join(filepath.Dir(filename), artifact.Path)
		}
	}
	if err = ValidateProviderSpec(&spec); err != nil {
		return nil, err
	}
	if err = CheckProviderAssets(ctx, &spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

func specArtifacts(spec *domain.ProviderBootstrapSpec) []*domain.BootstrapArtifact {
	artifacts := []*domain.BootstrapArtifact{&spec.Binary, &spec.Docker, &spec.Rootless}
	if spec.ToolsArchive != nil {
		artifacts = append(artifacts, spec.ToolsArchive)
	}
	return artifacts
}

func ValidateProviderSpec(spec *domain.ProviderBootstrapSpec) error {
	if spec == nil || spec.Version != 1 || spec.Architecture != "amd64" {
		return errors.New("provider bootstrap currently requires manifest version 1 and Linux amd64 assets")
	}
	if _, err := AdminScript(spec.Owner, nil); err != nil {
		return err
	}
	for _, artifact := range specArtifacts(spec) {
		if artifact.URL != "" {
			if filepath.Base(artifact.Path) != artifact.SHA256 {
				return errors.New("downloadable bootstrap assets must use a digest-named cache path")
			}
			if err := releaseassets.ValidateDownload(releaseassets.Download{URL: artifact.URL, SHA256: artifact.SHA256}); err != nil {
				return err
			}
		}
		if !filepath.IsAbs(artifact.Path) || filepath.Clean(artifact.Path) != artifact.Path || strings.ContainsAny(artifact.Path, "\x00\r\n") || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(artifact.SHA256) {
			return errors.New("provider bootstrap requires absolute asset paths and SHA256 checksums")
		}
	}
	if err := dataio.ValidateToolsImage(spec.ToolsImage); err != nil {
		return err
	}
	if spec.ToolsArchive == nil && !strings.Contains(spec.ToolsImage, "@sha256:") {
		return errors.New("a local tools image ID requires a pinned tools_archive; otherwise use a public registry digest")
	}
	return nil
}

func CheckProviderAssets(ctx context.Context, spec *domain.ProviderBootstrapSpec) error {
	if err := ValidateProviderSpec(spec); err != nil {
		return err
	}
	for _, artifact := range specArtifacts(spec) {
		if err := checkArtifact(ctx, *artifact); err != nil {
			return err
		}
	}
	file, err := elf.Open(spec.Binary.Path)
	if err != nil {
		return errors.New("bootstrap binary must be a Linux amd64 ELF executable")
	}
	defer file.Close()
	if (file.OSABI != elf.ELFOSABI_NONE && file.OSABI != elf.ELFOSABI_LINUX) || file.Machine != elf.EM_X86_64 || file.Class != elf.ELFCLASS64 || file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN {
		return errors.New("bootstrap binary architecture does not match Linux amd64")
	}
	return nil
}

const maxBootstrapArtifactSize int64 = 2 << 30

func checkArtifact(ctx context.Context, artifact domain.BootstrapArtifact) error {
	if artifact.URL != "" {
		if filepath.Base(artifact.Path) != artifact.SHA256 {
			return errors.New("invalid release asset cache path")
		}
		_, err := (releaseassets.Options{CacheDir: filepath.Dir(artifact.Path)}).Download(ctx, releaseassets.Download{URL: artifact.URL, SHA256: artifact.SHA256})
		return err
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxBootstrapArtifactSize {
		return errors.New("provider bootstrap asset must be an available regular file no larger than 2 GiB")
	}
	file, err := os.Open(artifact.Path)
	if err != nil {
		return errors.New("cannot read provider bootstrap asset")
	}
	defer file.Close()
	digest := sha256.New()
	buffer := make([]byte, 256<<10)
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		n, readErr := file.Read(buffer)
		if n > 0 {
			_, _ = digest.Write(buffer[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return errors.New("read provider bootstrap asset failed")
		}
	}
	if hex.EncodeToString(digest.Sum(nil)) != artifact.SHA256 {
		return errors.New("provider bootstrap asset SHA256 mismatch")
	}
	return nil
}
