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

DATA_DIR="/var/lib/pocketcargo/pb_data"
ENV_FILE="/etc/pocketcargo.env"
BACKUP_DIR="/var/backups/pocketcargo"
RETENTION=` + strconv.Itoa(retention) + `

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
stage="$(mktemp -d "${BACKUP_DIR}/.stage-${stamp}.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/pb_data"

if [ -d "$DATA_DIR" ]; then
  (cd "$DATA_DIR" && tar --exclude='*.db' --exclude='*.db-wal' --exclude='*.db-shm' -cf - .) | tar -C "$stage/pb_data" -xf -
  while IFS= read -r -d '' file; do
    rel="${file#"$DATA_DIR"/}"
    mkdir -p "$(dirname "$stage/pb_data/$rel")"
    sqlite3 "$file" ".backup '$stage/pb_data/$rel'"
  done < <(find "$DATA_DIR" -type f -name '*.db' -print0)
fi

if [ -f "$ENV_FILE" ]; then
  cp "$ENV_FILE" "$stage/pocketcargo.env"
  chmod 600 "$stage/pocketcargo.env"
fi

archive="${BACKUP_DIR}/pocketcargo-${stamp}.tar.gz"
tar -C "$stage" -czf "$archive" .
chmod 600 "$archive"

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
