package hostsetup

import (
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testPublicKey(t *testing.T) []byte {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return ssh.MarshalAuthorizedKey(key)
}

func TestBuildBootstrapAdminScript(t *testing.T) {
	publicKey := testPublicKey(t)
	script, err := BuildBootstrapAdminScript(
		"pcops",
		publicKey,
		"https://github.com/PocketCargo/pocketcargo/releases/download/v0.1.0/pocketcargo-linux-amd64",
		strings.Repeat("a", 64),
	)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("invalid bootstrap script: %v %s", err, out)
	}
	for _, required := range []string{
		"host install",
		"https://github.com/PocketCargo/pocketcargo/releases/download/v0.1.0/pocketcargo-linux-amd64",
		"sha256sum -c -",
		BootstrapBinaryPath,
		"Administrator preparation complete for %s",
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("bootstrap script missing %q", required)
		}
	}
}

func TestBuildBootstrapAdminScriptRejectsInvalidAssets(t *testing.T) {
	key := testPublicKey(t)
	cases := []struct {
		name string
		url  string
		sha  string
	}{
		{"http", "http://example.com/pocketcargo", strings.Repeat("a", 64)},
		{"query", "https://example.com/pocketcargo?token=x", strings.Repeat("a", 64)},
		{"short sha", "https://example.com/pocketcargo", "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildBootstrapAdminScript("pcops", key, tc.url, tc.sha); err == nil {
				t.Fatal("accepted invalid asset")
			}
		})
	}
}

func TestBuildBootstrapHardeningScript(t *testing.T) {
	script, err := BuildBootstrapHardeningScript("PcOps-Fixture123")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("invalid hardening script: %v %s", err, out)
	}
	for _, required := range []string{
		"chpasswd",
		"PermitRootLogin no",
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"sshd -t",
		"systemctl reload ssh",
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("hardening script missing %q", required)
		}
	}
}
