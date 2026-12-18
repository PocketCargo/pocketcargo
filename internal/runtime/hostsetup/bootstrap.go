package hostsetup

import (
	"errors"
	"fmt"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
)

// BootstrapBinaryPath is intentionally separate from /usr/local/bin so a
// local-machine bootstrap cannot replace the control-plane binary.
const BootstrapBinaryPath = "/usr/local/lib/pocketcargo/pocketcargo"

// BuildBootstrapAdminScript prepares the ordinary runtime account and installs
// the released PocketCargo binary used for the subsequent host init. It must be
// executed as root (or through passwordless sudo) by the initial administrator.
func BuildBootstrapAdminScript(owner string, publicKey []byte, binaryURL, binarySHA256 string) (string, error) {
	script, err := AdminScript(owner, publicKey)
	if err != nil {
		return "", err
	}
	binaryURL = strings.TrimSpace(binaryURL)
	binarySHA256 = strings.TrimSpace(binarySHA256)
	if err := releaseassets.ValidateDownload(releaseassets.Download{URL: binaryURL, SHA256: binarySHA256}); err != nil {
		return "", fmt.Errorf("invalid bootstrap binary asset: %w", err)
	}
	script = strings.TrimSpace(script) + "\n" + fmt.Sprintf(`
# Install the released PocketCargo binary for host init. Keep it separate from
# the control-plane binary so local bootstrap cannot replace the controller.
install -d -m 0755 /usr/local/lib/pocketcargo
curl -fsSL --proto '=https' --tlsv1.2 -o /tmp/pocketcargo-bootstrap %s
printf '%%s  %%s\n' %s /tmp/pocketcargo-bootstrap | sha256sum -c -
install -m 0755 /tmp/pocketcargo-bootstrap %s
rm -f /tmp/pocketcargo-bootstrap
`, shellescape.Quote(binaryURL), shellescape.Quote(binarySHA256), shellescape.Quote(BootstrapBinaryPath))
	return script, nil
}

// BuildBootstrapHardeningScript is run with the original administrator access
// after host init has succeeded. The runtime owner key is already verified; the
// script rotates the root recovery password and disables password/root SSH.
func BuildBootstrapHardeningScript(recoveryPassword string) (string, error) {
	recoveryPassword = strings.TrimSpace(recoveryPassword)
	if recoveryPassword == "" {
		return "", errors.New("recovery password is required")
	}
	return fmt.Sprintf(`#!/bin/bash
set -euo pipefail
umask 077
printf '%%s\n' %s | chpasswd
install -d -m 0755 /etc/ssh/sshd_config.d
cat >/etc/ssh/sshd_config.d/00-pocketcargo-bootstrap-hardening.conf <<'EOF'
PermitRootLogin no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
EOF
chmod 644 /etc/ssh/sshd_config.d/00-pocketcargo-bootstrap-hardening.conf
sshd -t
systemctl reload ssh 2>/dev/null || systemctl reload sshd
`, shellescape.Quote("root:"+recoveryPassword)), nil
}
