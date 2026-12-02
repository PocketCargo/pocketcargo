package hostsetup

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"golang.org/x/crypto/ssh"
)

// Explicitly destructive only to the empty dedicated test installation: original
// binaries/unit/manifest are backed up and restored, and Docker data is retained.
func TestReleaseInitVPS(t *testing.T) {
	if os.Getenv("PC_RELEASE_INIT_VPS_TEST") != "1" {
		t.Skip("dedicated pc-accept-p4 account and a generated preview bundle required")
	}
	root := os.Getenv("PC_RELEASE_PREVIEW_DIR")
	payload, err := os.ReadFile(filepath.Join(root, releaseassets.Filename))
	if err != nil {
		t.Fatal(err)
	}
	var manifest releaseassets.Manifest
	if err = json.Unmarshal(payload, &manifest); err != nil {
		t.Fatal(err)
	}
	if err = manifest.Validate(""); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(os.Getenv("PC_ATTACH_TEST_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(os.Getenv("PC_ATTACH_TEST_PORT"))
	if err != nil {
		t.Fatal(err)
	}
	expected := os.Getenv("PC_ATTACH_TEST_FINGERPRINT")
	if expected == "" {
		t.Fatal("verified SSH fingerprint required")
	}
	host := &domain.Host{AccessMode: domain.AccessModeSSH, IP: os.Getenv("PC_ATTACH_TEST_ADDRESS"), SSHPort: port, SSHUser: "pc-accept-p4", SSHKey: string(key), SSHKeyFingerprint: expected}
	runner, err := hostruntime.New(host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	run := func(script string, args ...string) (hostruntime.Result, error) {
		return runner.Run(ctx, hostruntime.Command{Program: "/bin/bash", Args: append([]string{"-c", script, "pc-release-test"}, args...), Timeout: 10 * time.Minute})
	}
	identity, err := run(`set -eu; test "$(id -u)" = 1002; test "$(id -un)" = pc-accept-p4; test ! -e "$HOME/.config/pocketcargo/host-binding"; containers=$("$HOME/bin/docker" --host unix:///run/user/1002/docker.sock ps -aq); test -z "$containers"; umask 077; mkdir "$HOME/.pc-release-install-lock"; mktemp -d "$HOME/.pc-release-qa.XXXXXXXX"`)
	if err != nil {
		t.Fatal("dedicated empty account required:", err)
	}
	stage := strings.TrimSpace(string(identity.Stdout))
	if !strings.HasPrefix(stage, "/home/pc-accept-p4/.pc-release-qa.") || strings.ContainsAny(stage, "\r\n") {
		t.Fatal("invalid QA staging path")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Minute)
		defer stop()
		_, err := runner.Run(cleanup, hostruntime.Command{Program: "/bin/bash", Args: []string{"-c", `set -eu
stage="$1"
export XDG_RUNTIME_DIR=/run/user/1002 DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1002/bus
if test -f "$stage/bundle-path"; then
 bundle=$(cat "$stage/bundle-path")
 case "$bundle" in "$HOME"/.local/lib/pocketcargo/docker/*) ;; *) exit 1;; esac
 if test -d "$stage/original-bundle"; then
  systemctl --user stop docker.service || true
  if test -d "$bundle"; then mv "$bundle" "$stage/qa-bundle"; fi
  mv "$stage/original-bundle" "$bundle"
 fi
 if test -L "$stage/original-docker"; then rm -f "$HOME/bin/docker"; mv "$stage/original-docker" "$HOME/bin/docker"; fi
 if test -f "$stage/original-unit"; then mv -f "$stage/original-unit" "$HOME/.config/systemd/user/docker.service"; fi
 if test -f "$stage/original-runtime.json"; then mv -f "$stage/original-runtime.json" "$HOME/.config/pocketcargo/runtime.json"; fi
 systemctl --user daemon-reload
 systemctl --user enable --now docker.service
fi
rm -rf -- "$stage"
rmdir "$HOME/.pc-release-install-lock"
`, "pc-release-restore", stage}, Timeout: 2 * time.Minute})
		if err != nil {
			t.Errorf("restore original dedicated installation: %v (backup %s)", err, stage)
		}
	}()
	upload := func(name string, source io.Reader) {
		t.Helper()
		_, err := runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; set -C; cat > "$1"`, "pc-release-copy", filepath.Join(stage, name)}, Stdin: source})
		if err != nil {
			t.Fatal(err)
		}
	}
	binary, err := os.Open(filepath.Join(root, "pocketcargo-linux-amd64"))
	if err != nil {
		t.Fatal(err)
	}
	upload("pocketcargo", binary)
	binary.Close()
	var redirected releaseassets.Manifest
	var served atomic.Value
	served.Store(manifest)
	files := http.FileServer(http.Dir(root))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/install.json" {
			json.NewEncoder(w).Encode(served.Load().(releaseassets.Manifest))
			return
		}
		if r.URL.Path == "/drift.json" {
			copy := served.Load().(releaseassets.Manifest)
			copy.ToolsImage = "sha256:" + strings.Repeat("b", 64)
			json.NewEncoder(w).Encode(copy)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := ssh.Dial("tcp", net.JoinHostPort(host.IP, strconv.Itoa(port)), &ssh.ClientConfig{User: host.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if sshkeys.Fingerprint(key) != expected {
			return errors.New("SSH fingerprint mismatch")
		}
		return nil
	}, HostKeyAlgorithms: []string{ssh.KeyAlgoECDSA256}, Timeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	listener, err := connection.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			remote, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer remote.Close()
				local, err := net.Dial("tcp", server.Listener.Addr().String())
				if err != nil {
					return
				}
				defer local.Close()
				go func() { io.Copy(local, remote) }()
				io.Copy(remote, local)
			}()
		}
	}()
	base := "https://" + listener.Addr().String()
	redirected = manifest
	redirected.Binary.URL = base + "/pocketcargo-linux-amd64"
	redirected.Docker.URL = base + "/docker.tgz"
	redirected.Rootless.URL = base + "/rootless.tgz"
	if manifest.ToolsArchive == nil {
		t.Fatal("preview tools archive required")
	}
	archive := *manifest.ToolsArchive
	archive.URL = base + "/pocketcargo-tools.tar"
	redirected.ToolsArchive = &archive
	served.Store(redirected)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	upload("fixture-ca.pem", strings.NewReader(string(cert)))
	_, err = run(`set -eu
stage="$1"
export XDG_RUNTIME_DIR=/run/user/1002 DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1002/bus
binary=$(readlink -f "$HOME/bin/docker")
case "$binary" in "$HOME"/.local/lib/pocketcargo/docker/*/bin/docker) ;; *) exit 1;; esac
bundle=$(dirname "$(dirname "$binary")")
printf '%s\n' "$bundle" > "$stage/bundle-path"
cp "$HOME/.config/pocketcargo/runtime.json" "$stage/original-runtime.json"
systemctl --user disable --now docker.service
mv "$HOME/bin/docker" "$stage/original-docker"
mv "$bundle" "$stage/original-bundle"
mv "$HOME/.config/systemd/user/docker.service" "$stage/original-unit"
rm -f "$HOME/.config/pocketcargo/runtime.json"
systemctl --user daemon-reload
chmod 700 "$stage/pocketcargo"
`, stage)
	if err != nil {
		t.Fatal("prepare dedicated installer reset:", err)
	}
	invoke := func(source string) (hostruntime.Result, error) {
		return runner.Run(ctx, hostruntime.Command{Program: "/usr/bin/env", Args: []string{"SSL_CERT_FILE=" + filepath.Join(stage, "fixture-ca.pem"), "POCKETCARGO_ENV_FILE=/not-used-by-host-init", filepath.Join(stage, "pocketcargo"), "host", "init", "--release-manifest", source, "--release-cache", filepath.Join(stage, "cache")}, Timeout: 12 * time.Minute})
	}
	result, err := invoke(base + "/install.json")
	if err != nil {
		t.Fatalf("automatic release init: %v %s %s", err, result.Stdout, result.Stderr)
	}
	var report hostruntime.Report
	if json.Unmarshal(result.Stdout, &report) != nil || !report.RuntimeAvailable || report.Profile == nil || report.Profile.ToolsImage != manifest.ToolsImage {
		t.Fatal("automatic init did not pin preview tools")
	}
	t.Log("PASS anonymous TLS manifest/artifact downloads, SHA256 verification, cold ordinary-user init and tools archive load")
	before, err := run(`systemctl --user show docker.service -p MainPID --value`)
	if err != nil {
		t.Fatal(err)
	}
	result, err = runner.Run(ctx, hostruntime.Command{Program: "/usr/bin/env", Args: []string{"POCKETCARGO_RELEASE_MANIFEST=https://127.0.0.1:1/not-contacted", filepath.Join(stage, "pocketcargo"), "host", "init"}})
	if err != nil {
		t.Fatal("repeat init must retain existing pin without fetching current release:", err)
	}
	after, err := run(`systemctl --user show docker.service -p MainPID --value`)
	if err != nil || string(before.Stdout) != string(after.Stdout) {
		t.Fatal("repeat init restarted Docker")
	}
	if _, err = invoke(base + "/drift.json"); err == nil {
		t.Fatal("init silently upgraded the pinned tools image")
	}
	final, err := Probe(ctx, &domain.Host{AccessMode: domain.AccessModeSSH, IP: host.IP, SSHPort: host.SSHPort, SSHUser: host.SSHUser, SSHKey: host.SSHKey, SSHKeyFingerprint: expected}, "")
	if err != nil || final.Profile == nil || final.Profile.ToolsImage != manifest.ToolsImage {
		t.Fatal("failed upgrade changed runtime pin")
	}
	t.Log(fmt.Sprintf("PASS repeat init reuses daemon and image pin; different release tools are rejected (owner UID %d)", report.Profile.OwnerUID))
}
