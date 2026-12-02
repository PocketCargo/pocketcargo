package hostsetup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestAdminScriptValidation(t *testing.T) {
	for _, name := range []string{"root", "", "pc;id", "../pc", "PC"} {
		if _, err := AdminScript(name, nil); err == nil {
			t.Fatalf("accepted account %q", name)
		}
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	authorized := ssh.MarshalAuthorizedKey(key)
	script, err := AdminScript("pcops", authorized)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("invalid script: %v %s", err, out)
	}
	if strings.Contains(script, "@@") {
		t.Fatal("unexpanded script placeholder")
	}
	for _, invalid := range [][]byte{append(append([]byte{}, authorized...), authorized...), append([]byte("no-pty "), authorized...), []byte("invalid")} {
		if _, err := AdminScript("pcops", invalid); err == nil {
			t.Fatal("accepted multiple keys or authorized_keys options")
		}
	}
}

func TestExtractBundleBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, entry string
		kind        byte
		valid       bool
	}{
		{"binary", "docker/docker", tar.TypeReg, true},
		{"traversal", "docker/../escape", tar.TypeReg, false},
		{"absolute", "/docker/docker", tar.TypeReg, false},
		{"dot", "docker/..", tar.TypeReg, false},
		{"symlink", "docker/docker", tar.TypeSymlink, false},
		{"hardlink", "docker/docker", tar.TypeLink, false},
		{"unexpected", "other/docker", tar.TypeReg, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			payload := []byte("fixture")
			h := &tar.Header{Name: tc.entry, Typeflag: tc.kind, Mode: 0755, Linkname: "outside"}
			if tc.kind == tar.TypeReg {
				h.Size = int64(len(payload))
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if tc.kind == tar.TypeReg {
				if _, err := tw.Write(payload); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(t.TempDir(), "bundle.tgz")
			if err := os.WriteFile(archive, buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(buf.Bytes())
			checksum := hex.EncodeToString(digest[:])
			target := t.TempDir()
			if err := extractBundle(archive, strings.Repeat("0", 64), target); err == nil {
				t.Fatal("accepted incorrect checksum")
			}
			entries, _ := os.ReadDir(target)
			if len(entries) != 0 {
				t.Fatal("wrote before checksum validation")
			}
			err := extractBundle(archive, checksum, target)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
			if tc.valid {
				info, err := os.Stat(filepath.Join(target, "docker"))
				if err != nil || info.Mode().Perm() != 0700 {
					t.Fatalf("unsafe extracted mode: %v %v", info, err)
				}
			}
		})
	}
}

func TestCanonicalParentsRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := canonicalParents(filepath.Join(link, "missing", "child")); err == nil {
		t.Fatal("accepted symlink parent")
	}
}

func TestAdminFingerprintFailureIsInformational(t *testing.T) {
	script, err := AdminScript("pcops", nil)
	if err != nil {
		t.Fatal(err)
	}
	start := strings.LastIndex(script, "# Fingerprint output")
	if start < 0 {
		t.Fatal("missing fingerprint output section")
	}
	keys := t.TempDir()
	for _, name := range []string{"ssh_host_dsa_key.pub", "ssh_host_ed25519_key.pub"} {
		if err = os.WriteFile(filepath.Join(keys, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	binaries := t.TempDir()
	stub := `#!/bin/sh
case "$2" in
 *dsa_key.pub) echo 'not a public key file' >&2; exit 1;;
 *) echo 'valid-ed25519-fingerprint';;
esac
`
	if err = os.WriteFile(filepath.Join(binaries, "ssh-keygen"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	section := strings.Replace(script[start:], "/etc/ssh/ssh_host_*_key.pub", `"$PC_TEST_KEY_DIR"/ssh_host_*_key.pub`, 1)
	command := exec.Command("bash", "-s")
	command.Stdin = strings.NewReader("set -euo pipefail\n" + section)
	command.Env = append(os.Environ(), "PATH="+binaries+":"+os.Getenv("PATH"), "PC_TEST_KEY_DIR="+keys)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fingerprint warning failed completed preparation: %v %s", err, output)
	}
	if !strings.Contains(string(output), "Warning:") || !strings.Contains(string(output), "valid-ed25519-fingerprint") {
		t.Fatalf("fingerprint output stopped after invalid key: %s", output)
	}
}
