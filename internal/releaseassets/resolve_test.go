package releaseassets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func cacheRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func fixtureManifest(base string) Manifest {
	artifact := Download{URL: base + "/asset", SHA256: digest([]byte("asset bytes"))}
	return Manifest{Schema: 1, Release: "v1.2.3", OS: "linux", Architecture: "amd64", Binary: artifact, Docker: artifact, Rootless: artifact, ToolsImage: "ghcr.io/example/tools@sha256:" + strings.Repeat("a", 64)}
}

func TestHTTPSResolveChecksumCacheAndNoCredentials(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("installer forwarded credentials")
		}
		hits.Add(1)
		w.Write([]byte("asset bytes"))
	}))
	defer server.Close()
	manifest := fixtureManifest(server.URL)
	file := filepath.Join(t.TempDir(), Filename)
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	options := Options{Version: "1.2.3", ManifestSource: file, ManifestSHA256: digest(data), CacheDir: cacheRoot(t), Client: server.Client()}
	resolved, err := options.Resolve(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("cache failed: %d downloads", hits.Load())
	}
	if info, err := os.Stat(resolved.Binary); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unsafe cache mode: %v %v", info, err)
	}
	if err = os.WriteFile(resolved.Binary, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = options.Resolve(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatal("corrupt cache not replaced using verified content")
	}
	// A persisted provider snapshot must recover the same bytes after cache loss,
	// independently of whichever release the controller now selects.
	snapshot := resolved.Manifest.Spec(resolved.Binary, resolved.Docker, resolved.Rootless, nil, "pcops")
	if snapshot.Binary.URL != manifest.Binary.URL || snapshot.Binary.SHA256 != manifest.Binary.SHA256 {
		t.Fatal("snapshot lost the immutable recovery descriptor")
	}
	if err = os.Remove(snapshot.Binary.Path); err != nil {
		t.Fatal(err)
	}
	recovery := Options{CacheDir: filepath.Dir(snapshot.Binary.Path), Client: server.Client()}
	path, err := recovery.Download(context.Background(), Download{URL: snapshot.Binary.URL, SHA256: snapshot.Binary.SHA256})
	if err != nil || path != snapshot.Binary.Path || hits.Load() != 3 {
		t.Fatalf("saved asset could not recover after cache loss: %s %v", path, err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = options.Resolve(canceled, true); !errors.Is(err, canceled.Err()) {
		t.Fatalf("cancellation ignored: %v", err)
	}
}

func TestManifestRejectsWrongVersionAndUnsafeAssets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Manifest)
	}{
		{"version", func(m *Manifest) { m.Release = "v1.2.4" }},
		{"architecture", func(m *Manifest) { m.Architecture = "arm64" }},
		{"http", func(m *Manifest) { m.Docker.URL = "http://example.test/docker" }},
		{"userinfo", func(m *Manifest) { m.Docker.URL = "https://user:secret@example.test/docker" }},
		{"query credentials", func(m *Manifest) { m.Docker.URL = "https://example.test/docker?token=secret" }},
		{"mutable image", func(m *Manifest) { m.ToolsImage = "example:latest" }},
		{"local ID without archive", func(m *Manifest) { m.ToolsImage = "sha256:" + strings.Repeat("a", 64) }},
		{"checksum", func(m *Manifest) { m.Docker.SHA256 = "invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixtureManifest("https://example.test")
			tc.change(&m)
			if m.Validate("v1.2.3") == nil {
				t.Fatal("accepted invalid manifest")
			}
		})
	}
	for _, version := range []string{"latest", "dev", "../v1.2.3", "v1.2", "v01.2.3"} {
		if _, err := CanonicalVersion(version); err == nil {
			t.Fatalf("accepted mutable/invalid version: %s", version)
		}
	}
}

func TestDownloadFailuresLeaveNoUsableCacheEntry(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/private":
			w.WriteHeader(404)
		case "/downgrade":
			http.Redirect(w, r, "http://example.test/asset", http.StatusFound)
		default:
			w.Write([]byte("untrusted bytes"))
		}
	}))
	defer server.Close()
	options := Options{CacheDir: cacheRoot(t), Client: server.Client()}
	for _, path := range []string{"/asset", "/private", "/downgrade"} {
		_, err := options.Download(context.Background(), Download{URL: server.URL + path, SHA256: digest([]byte("expected"))})
		if err == nil {
			t.Fatalf("accepted invalid asset %s", path)
		}
	}
	entries, err := os.ReadDir(options.CacheDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed download left cache artifacts: %v %v", entries, err)
	}
}

func TestReadManifestIsBoundedAndCannotDrift(t *testing.T) {
	m := fixtureManifest("https://example.test")
	data, _ := json.Marshal(m)
	file := filepath.Join(t.TempDir(), "manifest.json")
	for _, payload := range [][]byte{append(append([]byte{}, data...), data...), []byte(strings.Repeat(" ", 65537)), []byte(`{"schema":1,"unknown":"field"}`)} {
		if err := os.WriteFile(file, payload, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := (Options{ManifestSource: file}).Read(context.Background()); err == nil {
			t.Fatal("accepted oversized, trailing or unknown manifest content")
		}
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Options{ManifestSource: file, ManifestSHA256: strings.Repeat("0", 64)}).Read(context.Background()); err == nil {
		t.Fatal("accepted wrong manifest digest")
	}
	if _, err := (Options{Version: "dev"}).Read(context.Background()); err == nil {
		t.Fatal("dev selected a moving release implicitly")
	}
}
