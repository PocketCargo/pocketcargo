package controlplaneinstall

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func ServeArgs(o Options) []string {
	switch o.TLSMode {
	case ModeCaddyAuto, ModeCaddyCert, ModeProxy:
		return []string{"serve", "--http=127.0.0.1:8090"}
	case ModeGoAuto:
		return []string{"serve", o.Domain, "--http=0.0.0.0:80", "--https=0.0.0.0:443"}
	case ModeGoCert:
		return []string{"serve", "--http=0.0.0.0:80", "--https=0.0.0.0:443"}
	case ModeHTTP:
		return []string{"serve", "--http=0.0.0.0:80"}
	default:
		return []string{"serve", "--http=127.0.0.1:8090"}
	}
}

func RenderSystemdUnit(o Options) string {
	var builder strings.Builder
	builder.WriteString("[Unit]\n")
	builder.WriteString("Description=PocketCargo control plane\n")
	builder.WriteString("After=network-online.target\n")
	builder.WriteString("Wants=network-online.target\n\n")
	builder.WriteString("[Service]\n")
	builder.WriteString("Type=simple\n")
	builder.WriteString("User=pocketcargo\n")
	builder.WriteString("Group=pocketcargo\n")
	builder.WriteString("WorkingDirectory=/var/lib/pocketcargo\n")
	builder.WriteString("EnvironmentFile=/etc/pocketcargo.env\n")
	builder.WriteString("ExecStart=/usr/local/bin/pocketcargo " + strings.Join(ServeArgs(o), " ") + "\n")
	builder.WriteString("Restart=on-failure\n")
	builder.WriteString("RestartSec=5\n")
	builder.WriteString("NoNewPrivileges=true\n")
	builder.WriteString("PrivateTmp=true\n")
	builder.WriteString("ProtectSystem=full\n")
	builder.WriteString("ProtectHome=true\n")
	builder.WriteString("ReadWritePaths=/var/lib/pocketcargo\n")
	if o.NeedsPrivilegedPorts() {
		builder.WriteString("AmbientCapabilities=CAP_NET_BIND_SERVICE\n")
		builder.WriteString("CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n")
	}
	builder.WriteString("\n[Install]\n")
	builder.WriteString("WantedBy=multi-user.target\n")
	return builder.String()
}

func RenderCaddyfile(o Options) string {
	var builder strings.Builder
	builder.WriteString("# Managed by PocketCargo installer\n")
	builder.WriteString(o.Domain + " {\n")
	if o.TLSMode == ModeCaddyCert {
		builder.WriteString("    tls /etc/caddy/certs/pocketcargo.crt /etc/caddy/certs/pocketcargo.key\n")
	}
	builder.WriteString("    reverse_proxy 127.0.0.1:8090\n")
	builder.WriteString("    encode zstd gzip\n")
	builder.WriteString("}\n")
	return builder.String()
}

func RenderBackupScript(o Options) string {
	retention := o.BackupRetention
	if retention <= 0 {
		retention = 7
	}
	return `#!/usr/bin/env bash
set -euo pipefail
umask 077

DATA_DIR="${POCKETCARGO_BACKUP_DATA_DIR:-/var/lib/pocketcargo/pb_data}"
ENV_FILE="${POCKETCARGO_BACKUP_ENV_FILE:-/etc/pocketcargo.env}"
BACKUP_DIR="${POCKETCARGO_BACKUP_DIR:-/var/backups/pocketcargo}"
RETENTION=` + strconv.Itoa(retention) + `

stage=""
sqlite_stage=""
tmp_archive=""
cleanup() {
  if [ -n "$stage" ]; then rm -rf -- "$stage"; fi
  if [ -n "$sqlite_stage" ]; then rm -rf -- "$sqlite_stage"; fi
  if [ -n "$tmp_archive" ]; then rm -f -- "$tmp_archive"; fi
  return 0
}
trap cleanup EXIT
mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"
stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
stage="$(mktemp -d "${BACKUP_DIR}/.stage-${stamp}.XXXXXX")"
tmp_archive="$(mktemp "${BACKUP_DIR}/.archive-${stamp}.XXXXXX")"

if [ ! -f "$ENV_FILE" ] || [ ! -r "$ENV_FILE" ]; then
  echo "PocketCargo environment file $ENV_FILE is missing or unreadable; refusing to create an incomplete backup" >&2
  exit 1
fi

SERVICE_USER=""
if id -u pocketcargo >/dev/null 2>&1; then
  SERVICE_USER="pocketcargo"
fi
if [ -n "$SERVICE_USER" ] && ! command -v runuser >/dev/null 2>&1; then
  echo "runuser is required to back up SQLite databases as $SERVICE_USER" >&2
  exit 1
fi

mkdir -p "$stage/pb_data"
chmod 700 "$stage/pb_data"

run_sqlite_backup() {
  local source="$1" destination="$2"
  if [ -n "$SERVICE_USER" ]; then
    runuser -u "$SERVICE_USER" -- sqlite3 "$source" ".timeout 5000" ".backup '$destination'"
  else
    sqlite3 "$source" ".timeout 5000" ".backup '$destination'"
  fi
}

# Snapshot known PocketBase SQLite databases before copying regular files.
if [ -d "$DATA_DIR" ]; then
  if [ -z "$SERVICE_USER" ]; then
    echo "pocketcargo service account is missing; refusing to run SQLite backups as root" >&2
    exit 1
  fi
  sqlite_stage="$(mktemp -d "${TMPDIR:-/tmp}/pocketcargo-sqlite-stage.XXXXXX")"
  chmod 711 "$sqlite_stage"
  mkdir -p "$sqlite_stage/pb_data"
  chmod 700 "$sqlite_stage/pb_data"
  chown -hR "$SERVICE_USER:$SERVICE_USER" "$sqlite_stage/pb_data"
  for db in data.db auxiliary.db logs.db; do
    file="$DATA_DIR/$db"
    if [ -f "$file" ] && [ ! -L "$file" ]; then
      run_sqlite_backup "$file" "$sqlite_stage/pb_data/$db"
      mv -f -- "$sqlite_stage/pb_data/$db" "$stage/pb_data/$db"
    fi
  done
  rm -rf -- "$sqlite_stage"
  sqlite_stage=""
  set +e
  (cd "$DATA_DIR" && tar --exclude='./data.db' --exclude='./data.db-wal' --exclude='./data.db-shm' --exclude='./auxiliary.db' --exclude='./auxiliary.db-wal' --exclude='./auxiliary.db-shm' --exclude='./logs.db' --exclude='./logs.db-wal' --exclude='./logs.db-shm' -cf - .) | tar -C "$stage/pb_data" -xf -
  tar_status=("${PIPESTATUS[@]}")
  set -e
  if [ "${tar_status[0]}" -gt 1 ] || [ "${tar_status[1]}" -ne 0 ]; then
    echo "failed to copy PocketCargo data files" >&2
    exit 1
  fi
  if [ "${tar_status[0]}" -eq 1 ]; then
    echo "warning: some PocketCargo data files changed while being archived" >&2
  fi
  chmod 700 "$stage/pb_data"
fi

if [ -n "$SERVICE_USER" ]; then
  chown -hR "$SERVICE_USER:$SERVICE_USER" "$stage/pb_data"
fi

cp -- "$ENV_FILE" "$stage/pocketcargo.env"
chmod 600 "$stage/pocketcargo.env"
KEY_FILE="$(sed -n 's/^[[:space:]]*POCKETCARGO_MASTER_KEY_FILE[[:space:]]*=[[:space:]]*//p' "$ENV_FILE" | tail -n 1 | sed -e 's/[[:space:]]*$//' -e 's/^"//' -e 's/"$//' -e "s/^'//" -e "s/'$//")"
if [ -n "$KEY_FILE" ]; then
  if [ -L "$KEY_FILE" ] || [ ! -f "$KEY_FILE" ] || [ ! -r "$KEY_FILE" ] || [ ! -s "$KEY_FILE" ]; then
    echo "configured POCKETCARGO_MASTER_KEY_FILE is missing, empty, or unreadable; refusing to create an incomplete backup" >&2
    exit 1
  fi
  cp -- "$KEY_FILE" "$stage/pocketcargo.master.key"
  chmod 600 "$stage/pocketcargo.master.key"
fi

tar -C "$stage" -czf "$tmp_archive" .
chmod 600 "$tmp_archive"
archive="${BACKUP_DIR}/pocketcargo-${stamp}.tar.gz"
mv -f "$tmp_archive" "$archive"
tmp_archive=""

mapfile -t archives < <(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'pocketcargo-*.tar.gz' -printf '%T@ %p\n' | sort -nr | awk '{print $2}')
for ((i=RETENTION; i<${#archives[@]}; i++)); do
  rm -f -- "${archives[$i]}"
done
`
}

func RenderBackupService() string {
	return `[Unit]
Description=Back up PocketCargo control-plane data
After=local-fs.target

[Service]
Type=oneshot
ExecStart=/usr/local/lib/pocketcargo/backup.sh
Nice=10
IOSchedulingClass=idle
`
}

func RenderBackupTimer() string {
	return `[Unit]
Description=Daily PocketCargo control-plane backup

[Timer]
OnCalendar=daily
RandomizedDelaySec=10m
Persistent=true

[Install]
WantedBy=timers.target
`
}

func MergeEnv(existing map[string]string, o Options) (map[string]string, error) {
	out := make(map[string]string, len(existing)+8)
	for key, value := range existing {
		out[key] = value
	}
	if strings.TrimSpace(out["POCKETCARGO_MASTER_KEY"]) == "" &&
		strings.TrimSpace(out["POCKETCARGO_MASTER_KEY_FILE"]) == "" &&
		strings.TrimSpace(out["POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"]) == "" {
		generated, err := generateSecretHex(32)
		if err != nil {
			return nil, fmt.Errorf("generate master key: %w", err)
		}
		out["POCKETCARGO_MASTER_KEY"] = generated
	}
	if strings.TrimSpace(out["POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"]) == "" {
		generated, err := generateSecretHex(32)
		if err != nil {
			return nil, fmt.Errorf("generate backup-agent HMAC secret: %w", err)
		}
		out["POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"] = generated
	}
	out["POCKETCARGO_DATA_DIR"] = DataDir
	out["POCKETCARGO_UI_DIR"] = UIDir
	if o.Version != "" && o.Version != "dev" {
		out["POCKETCARGO_BOOTSTRAP_RELEASE"] = o.Version
	}
	if o.PublicURL != "" {
		out["POCKETCARGO_BACKUP_AGENT_ADMIN_URL"] = strings.TrimRight(o.PublicURL, "/")
	}
	if o.TLSMode == ModeGoCert {
		out["POCKETCARGO_TLS_CERT_FILE"] = TLSDir + "/pocketcargo.crt"
		out["POCKETCARGO_TLS_KEY_FILE"] = TLSDir + "/pocketcargo.key"
	} else {
		delete(out, "POCKETCARGO_TLS_CERT_FILE")
		delete(out, "POCKETCARGO_TLS_KEY_FILE")
	}
	return out, nil
}

func RenderEnvFile(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for _, key := range keys {
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(strconv.Quote(values[key]))
		builder.WriteString("\n")
	}
	return builder.String()
}

func ParseEnvFile(content []byte) map[string]string {
	values := map[string]string{}
	for _, rawLine := range strings.Split(string(content), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		}
		values[key] = value
	}
	return values
}
