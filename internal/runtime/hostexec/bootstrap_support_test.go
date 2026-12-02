package hostexec

import (
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestGenerateSSHKeyPair(t *testing.T) {
	privateKey, publicKey, err := GenerateSSHKeyPair()
	if err != nil {
		t.Fatalf("generate ssh key pair: %v", err)
	}
	if strings.TrimSpace(privateKey) == "" {
		t.Fatalf("expected private key")
	}
	if strings.TrimSpace(publicKey) == "" {
		t.Fatalf("expected public key")
	}

	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	if err != nil {
		t.Fatalf("parse generated private key: %v", err)
	}
	derived := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if derived != strings.TrimSpace(publicKey) {
		t.Fatalf("public key mismatch")
	}
}

func TestBuildBootstrapBashScript(t *testing.T) {
	bashScript, err := BuildBootstrapBashScript(BootstrapScriptOptions{
		Mode:              BootstrapModeSSH,
		ScriptBody:        "echo bootstrap",
		OpsUser:           "pcops",
		OpsPublicKey:      "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQDtest",
		OpsPassword:       "PcOps-test123",
		LitestreamVersion: "0.5.8",
	})
	if err != nil {
		t.Fatalf("build bootstrap bash script: %v", err)
	}

	if !strings.Contains(bashScript, "POCKETCARGO_BOOTSTRAP_MODE=ssh") {
		t.Fatalf("expected bootstrap mode in script")
	}
	if !strings.Contains(bashScript, "OPS_USER=pcops") {
		t.Fatalf("expected ops user in script")
	}
	if !strings.Contains(bashScript, "OPS_PASSWORD_B64=") {
		t.Fatalf("expected ops password in script")
	}
	if !strings.Contains(bashScript, "PC_SCRIPT_EOF") {
		t.Fatalf("expected embedded script marker")
	}
}

func TestEmbeddedBootstrapScriptInstallsLitestreamUnit(t *testing.T) {
	script, err := ResolveBootstrapScript()
	if err != nil {
		t.Fatalf("resolve bootstrap script: %v", err)
	}
	if !strings.Contains(script, "pocketcargo-litestream@.service") {
		t.Fatalf("expected litestream systemd template in bootstrap script")
	}
	if !strings.Contains(script, "ExecStart=/usr/bin/env litestream replicate -config /etc/pocketcargo/backups/%i.yml") {
		t.Fatalf("expected litestream ExecStart in bootstrap script")
	}
}

func TestEmbeddedBootstrapScriptGrantsPasswordlessSudoToOpsUser(t *testing.T) {
	script, err := ResolveBootstrapScript()
	if err != nil {
		t.Fatalf("resolve bootstrap script: %v", err)
	}
	if !strings.Contains(script, "NOPASSWD:ALL") {
		t.Fatalf("expected bootstrap script to grant passwordless sudo to ops user")
	}
}

func TestEmbeddedBootstrapScriptRestartsSSHAsynchronously(t *testing.T) {
	script, err := ResolveBootstrapScript()
	if err != nil {
		t.Fatalf("resolve bootstrap script: %v", err)
	}
	if !strings.Contains(script, "nohup bash -lc 'sleep 1; systemctl restart ssh || systemctl restart sshd' >/dev/null 2>&1 &") {
		t.Fatalf("expected bootstrap script to restart ssh asynchronously")
	}
}

// The sshd hardening block must be gated only by CONFIGURE_SSH, not by
// BOOTSTRAP_MODE, so local-mode bootstrap honors the same opt-in switch
// as ssh-mode (see docs/open-source-release-plan.md P4).
func TestEmbeddedBootstrapScriptGatesSSHHardeningByConfigureSSHOnly(t *testing.T) {
	script, err := ResolveBootstrapScript()
	if err != nil {
		t.Fatalf("resolve bootstrap script: %v", err)
	}
	if !strings.Contains(script, `if [[ "${CONFIGURE_SSH:-false}" == "true" ]]; then`) {
		t.Fatalf("expected sshd hardening to be gated by CONFIGURE_SSH only")
	}
	if strings.Contains(script, `"${BOOTSTRAP_MODE}" == "ssh" && "${CONFIGURE_SSH:-false}"`) {
		t.Fatalf("sshd hardening must not depend on BOOTSTRAP_MODE — local mode also needs the option")
	}
}

func TestBuildBootstrapBashScriptPropagatesConfigureSSH(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         BootstrapMode
		configureSSH bool
		expect       string
	}{
		{name: "ssh-on", mode: BootstrapModeSSH, configureSSH: true, expect: "CONFIGURE_SSH=true"},
		{name: "ssh-off", mode: BootstrapModeSSH, configureSSH: false, expect: "CONFIGURE_SSH=false"},
		{name: "local-on", mode: BootstrapModeLocal, configureSSH: true, expect: "CONFIGURE_SSH=true"},
		{name: "local-off", mode: BootstrapModeLocal, configureSSH: false, expect: "CONFIGURE_SSH=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bashScript, err := BuildBootstrapBashScript(BootstrapScriptOptions{
				Mode:              tc.mode,
				ScriptBody:        "echo bootstrap",
				OpsUser:           "pcops",
				OpsPublicKey:      "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQDtest",
				OpsPassword:       "PcOps-test123",
				LitestreamVersion: "0.5.8",
				ConfigureSSH:      tc.configureSSH,
			})
			if err != nil {
				t.Fatalf("build bootstrap bash script: %v", err)
			}
			if !strings.Contains(bashScript, tc.expect) {
				t.Fatalf("expected %q in bash script for %s", tc.expect, tc.name)
			}
		})
	}
}
