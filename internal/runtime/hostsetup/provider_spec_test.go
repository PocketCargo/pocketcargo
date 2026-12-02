package hostsetup

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
)

func providerSpecFixture(t *testing.T) *domain.ProviderBootstrapSpec {
	t.Helper()
	root := t.TempDir()
	header := make([]byte, 64)
	copy(header, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(header[16:], 2)
	binary.LittleEndian.PutUint16(header[18:], 62)
	binary.LittleEndian.PutUint32(header[20:], 1)
	binary.LittleEndian.PutUint16(header[52:], 64)
	asset := func(name string, data []byte) domain.BootstrapArtifact {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		return domain.BootstrapArtifact{Path: file, SHA256: hex.EncodeToString(sum[:])}
	}
	tools := asset("tools.tar", []byte("fixture tools"))
	return &domain.ProviderBootstrapSpec{Version: 1, Architecture: "amd64", Owner: "pcops", Binary: asset("pocketcargo", header), Docker: asset("docker.tgz", []byte("fixture docker")), Rootless: asset("rootless.tgz", []byte("fixture rootless")), ToolsImage: "sha256:" + strings.Repeat("a", 64), ToolsArchive: &tools}
}

func TestProviderSpecAssetsAndSnapshot(t *testing.T) {
	spec := providerSpecFixture(t)
	file := filepath.Join(filepath.Dir(spec.Binary.Path), "manifest.json")
	data, _ := json.Marshal(spec)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ProviderManifestEnv, file)
	loaded, err := LoadProviderSpec(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Owner != "pcops" || loaded.Binary.SHA256 != spec.Binary.SHA256 {
		t.Fatal("manifest snapshot changed")
	}
	if err = os.WriteFile(spec.Docker.Path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadProviderSpec(context.Background()); err == nil {
		t.Fatal("accepted changed asset before provisioning")
	}
}

func TestProviderSpecRejectsUnsafeConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*domain.ProviderBootstrapSpec)
	}{
		{"root", func(s *domain.ProviderBootstrapSpec) { s.Owner = "root" }},
		{"architecture", func(s *domain.ProviderBootstrapSpec) { s.Architecture = "arm64" }},
		{"mutable tools", func(s *domain.ProviderBootstrapSpec) { s.ToolsImage = "example:latest" }},
		{"missing archive", func(s *domain.ProviderBootstrapSpec) { s.ToolsArchive = nil }},
		{"relative asset", func(s *domain.ProviderBootstrapSpec) { s.Binary.Path = "binary" }},
		{"invalid checksum", func(s *domain.ProviderBootstrapSpec) { s.Docker.SHA256 = "abc" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := providerSpecFixture(t)
			tc.change(spec)
			if ValidateProviderSpec(spec) == nil {
				t.Fatal("accepted invalid spec")
			}
		})
	}
	spec := providerSpecFixture(t)
	if err := os.Remove(spec.Docker.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(spec.Rootless.Path, spec.Docker.Path); err != nil {
		t.Fatal(err)
	}
	if CheckProviderAssets(context.Background(), spec) == nil {
		t.Fatal("accepted symlink asset")
	}
	spec = providerSpecFixture(t)
	spec.Binary = spec.Docker
	if CheckProviderAssets(context.Background(), spec) == nil {
		t.Fatal("accepted non-ELF bootstrap binary")
	}
}

func TestProviderSpecResolvesReleaseAssetsWithoutLocalManifest(t *testing.T) {
	source := providerSpecFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, artifact := range specArtifacts(source) {
		data, err := os.ReadFile(artifact.Path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(root, artifact.SHA256), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	remote := func(a domain.BootstrapArtifact) releaseassets.Download {
		return releaseassets.Download{URL: "https://release.example/" + a.SHA256, SHA256: a.SHA256}
	}
	tools := remote(*source.ToolsArchive)
	manifest := releaseassets.Manifest{Schema: 1, Release: "v1.2.3", OS: "linux", Architecture: "amd64", Binary: remote(source.Binary), Docker: remote(source.Docker), Rootless: remote(source.Rootless), ToolsImage: source.ToolsImage, ToolsArchive: &tools}
	file := filepath.Join(t.TempDir(), "install.json")
	data, _ := json.Marshal(manifest)
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ProviderManifestEnv, "")
	t.Setenv("POCKETCARGO_BOOTSTRAP_RELEASE", "v1.2.3")
	t.Setenv("POCKETCARGO_RELEASE_MANIFEST", file)
	t.Setenv("POCKETCARGO_RELEASE_CACHE_DIR", root)
	t.Setenv("POCKETCARGO_RUNTIME_OWNER", "pcops")
	resolved, err := LoadProviderSpec(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Binary.Path != filepath.Join(root, source.Binary.SHA256) || resolved.ToolsImage != source.ToolsImage || resolved.ToolsArchive == nil {
		t.Fatal("release manifest not materialized into the pinned provider snapshot")
	}
}
