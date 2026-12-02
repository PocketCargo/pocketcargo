package agentexec

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
)

func storageFixture(t *testing.T, header *tar.Header) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	if err := archive.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
func TestStorageArchiveBoundary(t *testing.T) {
	valid := storageFixture(t, &tar.Header{Name: "storage/private.txt", Typeflag: tar.TypeReg, Mode: 0600})
	if err := validateStorageArchive(valid); err != nil {
		t.Fatal(err)
	}
	for _, header := range []*tar.Header{
		{Name: "../outside", Typeflag: tar.TypeReg, Mode: 0600},
		{Name: "/storage/outside", Typeflag: tar.TypeReg, Mode: 0600},
		{Name: "storage/../../outside", Typeflag: tar.TypeReg, Mode: 0600},
		{Name: "storage/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0600},
		{Name: "storage/link", Typeflag: tar.TypeLink, Linkname: "storage/other", Mode: 0600},
		{Name: "storage/setuid", Typeflag: tar.TypeReg, Mode: 04755},
	} {
		if err := validateStorageArchive(storageFixture(t, header)); err == nil {
			t.Fatalf("accepted unsafe entry %s", header.Name)
		}
	}
	valid[len(valid)-1] ^= 1
	if err := validateStorageArchive(valid); err == nil {
		t.Fatal("accepted corrupt gzip checksum")
	}
}

func TestStreamingRestoreKeepsCredentialsOutOfDocument(t *testing.T) {
	cfg := corecfg.BackupStorageConfig{AccessKey: "fixture-access", SecretKey: "fixture-secret", Endpoint: "https://fixture.invalid", Region: "fixture", ForcePathStyle: true}
	doc, env, err := streamingRestoreDocuments("s3://bucket/selected-generation", instanceruntime.Paths{DBPath: "/instances/new-generation/data.db"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{cfg.AccessKey, cfg.SecretKey} {
		if bytes.Contains(doc, []byte(value)) {
			t.Fatal("restore document contains credentials")
		}
		if !bytes.Contains(env, []byte(value)) {
			t.Fatal("restore environment missing credentials")
		}
	}
	if !bytes.Contains(doc, []byte("selected-generation")) || !bytes.Contains(doc, []byte("force-path-style")) {
		t.Fatal("source replica configuration missing")
	}
	if _, _, err = streamingRestoreDocuments("s3://user:password@bucket/path", instanceruntime.Paths{}, cfg); err == nil {
		t.Fatal("accepted credentials in replica URL")
	}
}

func TestRootlessGlobalConfigUsesProfileAndProcessMode(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("ordinary account required")
	}
	root := t.TempDir()
	profile := &domain.HostRuntimeProfile{Version: 1, Kind: "rootless", OwnerUID: os.Geteuid(), OwnerGID: os.Getegid(), OwnerUser: "fixture", HomeDir: root, RuntimeDir: "/run/user/" + strconv.Itoa(os.Geteuid()), DockerSocket: "/run/user/" + strconv.Itoa(os.Geteuid()) + "/docker.sock", DockerBinary: root + "/bin/docker", InstanceRoot: root + "/instances", ConfigRoot: root + "/config", StateRoot: root + "/state", ToolsImage: "sha256:" + strings.Repeat("a", 64)}
	r, err := newContainerRuntime(&domain.Host{ID: "fixture", AccessMode: domain.AccessModeLocal, RuntimeProfile: profile})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := r.global(corecfg.BackupRuntimeConfig{HMACSecret: "fixture-only", AdminURL: "https://fixture.invalid"}, "revision-one")
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err = json.Unmarshal(doc, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["litestream_mode"] != "process" || cfg["state_dir"] != profile.StateRoot || cfg["instance_config_dir"] != profile.ConfigRoot+"/instances" || cfg["runtime_revision"] != "revision-one" {
		t.Fatalf("incorrect profile config: %v", cfg)
	}
}
