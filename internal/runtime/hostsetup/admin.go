// Package hostsetup separates one-time administrator preparation from ordinary
// account initialization and runtime attachment.
package hostsetup

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"
)

var accountName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// AdminScript is a reviewable Ubuntu preparation step. It never installs a
// rootful daemon, grants sudo, resets passwords or rewrites SSH service settings.
func AdminScript(user string, publicKey []byte) (string, error) {
	if !accountName.MatchString(user) || user == "root" {
		return "", errors.New("choose a dedicated ordinary Linux account")
	}
	key := ""
	if len(publicKey) > 0 {
		parsed, _, options, rest, err := ssh.ParseAuthorizedKey(publicKey)
		if err != nil || len(options) > 0 || len(strings.TrimSpace(string(rest))) > 0 {
			return "", errors.New("public key file must contain one SSH key without authorized_keys options")
		}
		key = base64.StdEncoding.EncodeToString(ssh.MarshalAuthorizedKey(parsed))
	}
	script := `#!/bin/bash
set -euo pipefail
[[ $EUID == 0 ]] || { echo 'Run host install with sudo.' >&2; exit 1; }
. /etc/os-release
[[ $ID == ubuntu && ( $VERSION_ID == 24.04 || $VERSION_ID == 26.04 ) ]] || { echo 'host install currently supports Ubuntu 24.04/26.04.' >&2; exit 1; }
[[ -d /run/systemd/system && $(stat -fc %T /sys/fs/cgroup) == cgroup2fs ]] || { echo 'systemd and cgroup v2 are required.' >&2; exit 1; }
owner='@@USER@@'
exec 9>/run/lock/pocketcargo-host-install.lock
flock 9
if id "$owner" >/dev/null 2>&1; then
 [[ $(id -u "$owner") != 0 ]] || exit 1
 for group in $(id -Gn "$owner"); do
  case "$group" in root|sudo|wheel|docker) echo 'Existing account has privileged group membership; choose a dedicated account.' >&2; exit 1;; esac
 done
fi
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=l
apt-get update
apt-get install -y --no-install-recommends uidmap rootlesskit slirp4netns fuse-overlayfs dbus-user-session iptables ca-certificates apparmor curl
if ! id "$owner" >/dev/null 2>&1; then useradd --create-home --user-group --shell /bin/bash "$owner"; fi
home_dir=$(getent passwd "$owner" | cut -d: -f6)
[[ $home_dir == /* && $home_dir != / && $home_dir != /root && ! -L $home_dir ]] || { echo 'Invalid runtime owner home.' >&2; exit 1; }
[[ $(readlink -f "$home_dir") == "$home_dir" && $(stat -c %u "$home_dir") == $(id -u "$owner") ]] || { echo 'Owner home must be canonical and owned by that account.' >&2; exit 1; }
for mapping in /etc/subuid /etc/subgid; do
 awk -F: -v owner="$owner" '
  $1==owner && $2>=65536 && $3>=65536 {found=1}
  {names[NR]=$1; starts[NR]=$2; ends[NR]=$2+$3-1}
  END {
   if (!found) exit 1
   for (i=1;i<=NR;i++) if (names[i]==owner)
    for (j=1;j<=NR;j++) if (j!=i && starts[i]<=ends[j] && starts[j]<=ends[i]) exit 1
  }' "$mapping" || { echo "Missing or overlapping subordinate mapping in $mapping; allocate a non-overlapping range as administrator and rerun." >&2; exit 1; }
done
[[ -x /usr/bin/rootlesskit && -x /usr/bin/newuidmap && -x /usr/bin/newgidmap ]] || { echo 'Missing packaged user namespace tools.' >&2; exit 1; }
modprobe nf_tables
# Allow the rootless Docker daemon to publish Traefik on ports 80/443.
install -d -m 0755 /etc/sysctl.d
cat >/etc/sysctl.d/99-pocketcargo-ingress.conf <<'EOF'
net.ipv4.ip_unprivileged_port_start=80
EOF
sysctl -p /etc/sysctl.d/99-pocketcargo-ingress.conf >/dev/null 2>&1 || sysctl -w net.ipv4.ip_unprivileged_port_start=80 >/dev/null 2>&1 || true
loginctl enable-linger "$owner"
systemctl start "user@$(id -u "$owner").service"
key_base64='@@KEY@@'
if [[ -n $key_base64 ]]; then
 # Never follow a pre-existing SSH path into other administrator files.
 [[ ! -L $home_dir/.ssh && ! -L $home_dir/.ssh/authorized_keys ]] || { echo 'Refusing symlink SSH paths.' >&2; exit 1; }
 key=$(printf '%s' "$key_base64" | base64 -d)
 # Append as the owner so no privileged write follows an account-controlled link.
 runuser -u "$owner" -- /bin/sh -c 'umask 077; mkdir -p "$(dirname "$1")"; chmod 700 "$(dirname "$1")"; touch "$1"; if ! grep -Fxq -- "$2" "$1"; then printf "\n%s\n" "$2" >> "$1"; fi; chmod 600 "$1"' pc-authorized-key "$home_dir/.ssh/authorized_keys" "$key"
fi
printf 'Administrator preparation complete for %s (UID %s).\n' "$owner" "$(id -u "$owner")"
printf 'Next: run pocketcargo host init as %s. Do not run the PocketCargo service as root.\n' "$owner"
# Fingerprint output is informational. Retired or malformed keys must not
# turn completed preparation into a failed install (e.g. disabled DSA keys).
for key in /etc/ssh/ssh_host_*_key.pub; do
 [[ -f $key ]] || continue
 if ! ssh-keygen -lf "$key"; then
  printf 'Warning: cannot read host key fingerprint: %s; skipping.\n' "$key" >&2
 fi
done
`
	return strings.NewReplacer("@@USER@@", user, "@@KEY@@", key).Replace(script), nil
}
