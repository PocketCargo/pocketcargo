#!/usr/bin/env bash
set -euo pipefail

OPS_USER="${OPS_USER:-pcops}"
OPS_PUBKEY_B64="${OPS_PUBKEY_B64:-}"
OPS_PASSWORD_B64="${OPS_PASSWORD_B64:-}"
BOOTSTRAP_MODE="${POCKETCARGO_BOOTSTRAP_MODE:-ssh}"
LITESTREAM_VERSION="${LITESTREAM_VERSION:-0.5.8}"

if [[ -z "${OPS_PUBKEY_B64}" ]]; then
  echo "OPS_PUBKEY_B64 is required" >&2
  exit 1
fi
if [[ -z "${OPS_PASSWORD_B64}" ]]; then
  echo "OPS_PASSWORD_B64 is required" >&2
  exit 1
fi

if ! [[ "${OPS_USER}" =~ ^[a-z_][a-z0-9_-]*$ ]]; then
  echo "Invalid OPS_USER: ${OPS_USER}" >&2
  exit 1
fi

if [[ "${BOOTSTRAP_MODE}" != "local" && "${BOOTSTRAP_MODE}" != "ssh" ]]; then
  echo "Invalid POCKETCARGO_BOOTSTRAP_MODE: ${BOOTSTRAP_MODE}" >&2
  exit 1
fi

if [[ "$(id -u)" != "0" ]]; then
  echo "bootstrap requires root privileges" >&2
  exit 1
fi

export DEBIAN_FRONTEND=noninteractive

wait_for_cloud_init() {
  if command -v cloud-init >/dev/null 2>&1; then
    cloud-init status --wait >/dev/null 2>&1 || true
  fi
}

wait_for_apt_idle() {
  local waited=0
  while fuser /var/lib/dpkg/lock >/dev/null 2>&1 || \
        fuser /var/lib/dpkg/lock-frontend >/dev/null 2>&1 || \
        fuser /var/lib/apt/lists/lock >/dev/null 2>&1 || \
        fuser /var/cache/apt/archives/lock >/dev/null 2>&1 || \
        pgrep -x apt >/dev/null 2>&1 || \
        pgrep -x apt-get >/dev/null 2>&1 || \
        pgrep -x dpkg >/dev/null 2>&1; do
    sleep 2
    waited=$((waited + 2))
    if [[ "${waited}" -ge 300 ]]; then
      echo "Timed out waiting for apt/dpkg locks to clear" >&2
      return 1
    fi
  done
}

wait_for_cloud_init
wait_for_apt_idle

apt-get update
apt-get install -y --no-install-recommends \
  ca-certificates \
  curl \
  gnupg \
  jq \
  lsb-release \
  sqlite3 \
  sudo

if ! id -u "${OPS_USER}" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "${OPS_USER}"
fi
OPS_PASSWORD="$(printf '%s' "${OPS_PASSWORD_B64}" | base64 -d)"
echo "${OPS_USER}:${OPS_PASSWORD}" | chpasswd

install -d -m 700 "/home/${OPS_USER}/.ssh"
printf '%s' "${OPS_PUBKEY_B64}" | base64 -d >"/home/${OPS_USER}/.ssh/authorized_keys"
printf '\n' >>"/home/${OPS_USER}/.ssh/authorized_keys"
chmod 600 "/home/${OPS_USER}/.ssh/authorized_keys"
chown -R "${OPS_USER}:${OPS_USER}" "/home/${OPS_USER}/.ssh"

usermod -aG sudo "${OPS_USER}" || true
install -d -m 0755 /etc/sudoers.d
cat >"/etc/sudoers.d/90-pocketcargo-${OPS_USER}" <<EOF
${OPS_USER} ALL=(ALL) NOPASSWD:ALL
EOF
chmod 0440 "/etc/sudoers.d/90-pocketcargo-${OPS_USER}"

install -m 0755 -d /etc/apt/keyrings
if [[ ! -f /etc/apt/keyrings/docker.gpg ]]; then
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg | gpg --dearmor -o /etc/apt/keyrings/docker.gpg
  chmod a+r /etc/apt/keyrings/docker.gpg
fi

source /etc/os-release
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu ${VERSION_CODENAME} stable" \
  >/etc/apt/sources.list.d/docker.list

apt-get update
wait_for_apt_idle
apt-get install -y --no-install-recommends \
  containerd.io \
  docker-buildx-plugin \
  docker-ce \
  docker-ce-cli \
  docker-compose-plugin

cat >/etc/docker/daemon.json <<'EOF'
{
  "log-driver": "json-file",
  "log-opts": {
    "max-size": "10m",
    "max-file": "3"
  },
  "live-restore": true
}
EOF

systemctl enable docker
systemctl restart docker
usermod -aG docker "${OPS_USER}" || true

ARCH="$(dpkg --print-architecture)"
case "${ARCH}" in
  amd64) LITESTREAM_ARCH="x86_64" ;;
  arm64) LITESTREAM_ARCH="arm64" ;;
  *) LITESTREAM_ARCH="" ;;
esac
if [[ -n "${LITESTREAM_ARCH}" ]]; then
  LITESTREAM_DEB="/tmp/litestream-${LITESTREAM_VERSION}-${LITESTREAM_ARCH}.deb"
  curl -fsSL -o "${LITESTREAM_DEB}" \
    "https://github.com/benbjohnson/litestream/releases/download/v${LITESTREAM_VERSION}/litestream-${LITESTREAM_VERSION}-linux-${LITESTREAM_ARCH}.deb" || true
  if [[ -f "${LITESTREAM_DEB}" ]]; then
    wait_for_apt_idle
    apt-get install -y "${LITESTREAM_DEB}" || true
    rm -f "${LITESTREAM_DEB}"
  fi
fi

install -d -m 0755 /opt/pocketcargo/instances
install -d -m 0755 /opt/pocketcargo/traefik
install -d -m 0700 /opt/pocketcargo/backups
install -d -m 0755 /opt/pocketcargo/backups/litestream
install -d -m 0755 /etc/pocketcargo/backups

cat >/etc/systemd/system/pocketcargo-litestream@.service <<'EOF'
[Unit]
Description=PocketCargo Litestream replication for %i
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
Group=root
EnvironmentFile=-/etc/pocketcargo/backups/%i.env
ExecStart=/usr/bin/env litestream replicate -config /etc/pocketcargo/backups/%i.yml
Restart=always
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ReadWritePaths=/opt/pocketcargo/instances /opt/pocketcargo/backups

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
chown -R "${OPS_USER}:${OPS_USER}" /opt/pocketcargo/instances /opt/pocketcargo/traefik /opt/pocketcargo/backups

if [[ "${CONFIGURE_SSH:-false}" == "true" ]]; then
  passwd -l root >/dev/null 2>&1 || true
  install -d -m 0755 /etc/ssh/sshd_config.d
  cat >/etc/ssh/sshd_config.d/99-pocketcargo.conf <<'EOF'
PasswordAuthentication no
KbdInteractiveAuthentication no
ChallengeResponseAuthentication no
PubkeyAuthentication yes
PermitRootLogin no
UsePAM yes
X11Forwarding no
AllowAgentForwarding no
AllowTcpForwarding no
EOF
  sshd -t
  nohup bash -lc 'sleep 1; systemctl restart ssh || systemctl restart sshd' >/dev/null 2>&1 &
fi
