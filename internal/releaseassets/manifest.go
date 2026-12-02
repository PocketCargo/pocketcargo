// Package releaseassets resolves versioned, checksum-pinned installation assets.
// It never accepts registry credentials or changes an installed host's version.
package releaseassets

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
)

const Filename = "pocketcargo-install-linux-amd64.json"
const DefaultReleaseBase = "https://github.com/PocketCargo/pocketcargo/releases/download"

var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var versionPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?(\+[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)

type Download struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Schema       int       `json:"schema"`
	Release      string    `json:"release"`
	OS           string    `json:"os"`
	Architecture string    `json:"architecture"`
	Binary       Download  `json:"binary"`
	Docker       Download  `json:"docker"`
	Rootless     Download  `json:"rootless"`
	ToolsImage   string    `json:"tools_image"`
	ToolsArchive *Download `json:"tools_archive,omitempty"`
}

func CanonicalVersion(value string) (string, error) {
	if !versionPattern.MatchString(value) {
		return "", errors.New("select an explicit semantic release version, for example v1.2.3; development/latest aliases are not installation versions")
	}
	core, _, _ := strings.Cut(value, "+")
	if _, pre, hasPre := strings.Cut(core, "-"); hasPre {
		for _, part := range strings.Split(pre, ".") {
			numeric := true
			for _, char := range part {
				if char < '0' || char > '9' {
					numeric = false
					break
				}
			}
			if numeric && len(part) > 1 && part[0] == '0' {
				return "", errors.New("numeric prerelease components cannot have leading zeroes")
			}
		}
	}
	return "v" + strings.TrimPrefix(value, "v"), nil
}

func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return errors.New("release asset URLs must use HTTPS without embedded credentials or fragments")
	}
	return nil
}

func (m Manifest) Validate(expected string) error {
	if m.Schema != 1 || m.OS != "linux" || m.Architecture != "amd64" {
		return errors.New("unsupported install manifest; schema 1 and linux/amd64 are required")
	}
	version, err := CanonicalVersion(m.Release)
	if err != nil {
		return err
	}
	if version != m.Release {
		return errors.New("install manifest release must include its canonical v prefix")
	}
	if expected != "" && version != expected {
		return errors.New("install manifest does not match the requested release")
	}
	for _, item := range []Download{m.Binary, m.Docker, m.Rootless} {
		if err = ValidateDownload(item); err != nil {
			return err
		}
	}
	if err = dataio.ValidateToolsImage(m.ToolsImage); err != nil {
		return err
	}
	if m.ToolsArchive != nil {
		if err = ValidateDownload(*m.ToolsArchive); err != nil {
			return err
		}
	} else if !strings.Contains(m.ToolsImage, "@sha256:") {
		return errors.New("release tools image requires a registry digest or checksum-pinned tools archive")
	}
	return nil
}

func ValidateDownload(d Download) error {
	if err := ValidateURL(d.URL); err != nil {
		return err
	}
	u, _ := url.Parse(d.URL)
	if u.RawQuery != "" {
		return errors.New("manifest asset URLs must be static public URLs without query credentials")
	}
	if !digestPattern.MatchString(d.SHA256) {
		return errors.New("release assets require lowercase SHA256 checksums")
	}
	return nil
}

func ManifestURL(base, version string) (string, error) {
	version, err := CanonicalVersion(version)
	if err != nil {
		return "", err
	}
	raw := strings.TrimRight(base, "/") + "/" + url.PathEscape(version) + "/" + Filename
	if err = ValidateURL(raw); err != nil {
		return "", fmt.Errorf("invalid release base: %w", err)
	}
	return raw, nil
}

func (m Manifest) Spec(binary, docker, rootless string, tools *domain.BootstrapArtifact, owner string) *domain.ProviderBootstrapSpec {
	return &domain.ProviderBootstrapSpec{Version: 1, Architecture: m.Architecture, Owner: owner, Binary: domain.BootstrapArtifact{Path: binary, SHA256: m.Binary.SHA256, URL: m.Binary.URL}, Docker: domain.BootstrapArtifact{Path: docker, SHA256: m.Docker.SHA256, URL: m.Docker.URL}, Rootless: domain.BootstrapArtifact{Path: rootless, SHA256: m.Rootless.SHA256, URL: m.Rootless.URL}, ToolsImage: m.ToolsImage, ToolsArchive: tools}
}
