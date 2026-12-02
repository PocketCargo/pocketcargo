package provider

import (
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
)

func TestRootlessCloudInitContainsPublicKeyOnly(t *testing.T) {
	private, public, err := hostexec.GenerateSSHKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	data, err := rootlessCloudInit("pcops", public)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, "ssh_pwauth: false") || !strings.Contains(data, "disable_root: true") || strings.Contains(data, private) || strings.Contains(data, "PRIVATE KEY") {
		t.Fatal("cloud-init contains privileged credentials or enables password login")
	}
	if !strings.Contains(data, base64.StdEncoding.EncodeToString([]byte(public+"\n"))) {
		t.Fatal("runtime owner public key absent")
	}
	encoded := strings.TrimSpace(strings.SplitN(data, "runcmd:\n  - ", 2)[1])
	var argv []string
	if err = json.Unmarshal([]byte(encoded), &argv); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", "-n")
	command.Stdin = strings.NewReader(argv[2])
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("invalid first-boot script: %v %s", err, out)
	}
	for _, forbidden := range []string{"NOPASSWD", "usermod -aG docker", "OPS_PASSWORD_B64"} {
		if strings.Contains(argv[2], forbidden) {
			t.Fatalf("first-boot grants persistent privilege: %s", forbidden)
		}
	}
}
