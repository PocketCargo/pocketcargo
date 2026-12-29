# PocketCargo

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![CI](https://github.com/pocketcargo/pocketcargo/actions/workflows/ci.yml/badge.svg)](https://github.com/pocketcargo/pocketcargo/actions/workflows/ci.yml)

Open-source, single-user PocketBase deployment and operations. One installation can manage multiple hosts and PocketBase instances. DigitalOcean is the supported provider in the first merged version; you can also bring your own Linux host.

The Go module is `github.com/pocketcargo/pocketcargo`. The first merged release is `v0.1.0`; see the [GitHub releases page](https://github.com/PocketCargo/pocketcargo/releases).

## Architecture

```mermaid
graph TD
    subgraph Control Plane ["Control Plane (PocketCargo)"]
        API["HTTP API\n/api/hosts\n/api/groups\n/api/instances\n/api/vps"]
        TaskExec["Task Executor\n(in-process)"]
        PB["PocketBase\n(embedded)"]
        API --> PB
        API --> TaskExec
    end

    subgraph Host["Managed Host (Linux)"]
        Docker["Docker\n(container runtime)"]
        Agent["pocketcargo-agent\n(backup daemon)"]
        Instances["PocketBase instances\n(containers)"]
        Docker --> Instances
        Agent -->|daily_full backup| Instances
    end

    subgraph CLI["pccli"]
        DeviceAuth["Device Code Auth"]
    end

    TaskExec -->|SSH / local exec| Host
    Agent -->|HMAC-signed callbacks| API
    CLI -->|token auth| API
    User -->|browser| API
```

**Data model:** A `host` is a Linux machine. Each self-hosted host has at most one active `group`, which organises its instances. Each `instance` is a PocketBase container managed by Docker. Tasks drive all async operations (bootstrap, start, stop, backup).

## Prerequisites

| Tool   | Version       | Notes                              |
|--------|---------------|------------------------------------|
| Go     | 1.25+         | `go version`                       |
| Node   | 20.19+ / 22.12+ | required only for frontend dev/build |
| Docker | any recent    | required to run managed instances  |

## Quick Start

### First run (fresh environment)

```bash
cp .env.example .env
# Edit .env — set POCKETCARGO_MASTER_KEY:
#   openssl rand -hex 32

# Create a superuser and a PocketCargo user:
go run ./cmd/pocketcargo setup-superuser --dir ./pb_data \
  --email admin@example.com --password 'StrongPass123!'
go run ./cmd/pocketcargo setup-user --dir ./pb_data \
  --email user@example.com --password 'StrongPass123!' --name 'pocketcargo-user'

# Start the server:
go run ./cmd/pocketcargo serve --dir ./pb_data
```

### Frontend (dev server)

```bash
cd frontend
npm install
npm run dev   # http://localhost:5173
```

### Run tests

```bash
go test ./...
```

Current role:
- single-user self-hosted PocketCargo
- multiple local, remote, or DigitalOcean hosts
- multiple managed instances
- no billing or managed-cloud purchase flows
- no separate Pro edition or license key

Implemented (current):
- embedded PocketBase runtime bootstrapped in Go
- PocketCargo collections + migrations (`hosts`, `groups`, `instances`, `tasks`)
- authenticated user APIs (`/api/hosts`, `/api/groups`, `/api/vps`, `/api/instances`)
- in-process task executor (notification + fallback polling)
- host bootstrap runtime (`local` on native Linux, `ssh` for remote hosts)
- ordinary-user Rootless host preparation and attachment, including DigitalOcean first-boot bootstrap
- instance lifecycle task runtime execution (`start` / `restart` / `stop` / `destroy`)
- custom PocketBase application image catalog in Settings, with application/version selection when creating instances ([runtime contract](docs/custom-images.md))
- release drafts include application images; stopped image upgrades pin a registry digest and retain host-local database/attachment checkpoints for release recovery
- backup runtime execution (`backup_manual` / `final_backup` / `daily_full_backup`)
- CLI-compatible instance list API (`GET /api/instances`)
- backup APIs (`GET/POST /api/instance-backups`)
- vps credential API (`GET /api/vps/:id/credentials`) for generated SSH private key + sudo password retrieval
- task observability API/UI (`GET /api/tasks`, `GET /api/tasks/:id`, **Tasks** page) and `pccli tasks list|get`
- explicit rootless backup-agent/runtime tools upgrade via `POST /api/vps/:id/upgrade-agent`, VPS detail UI, and `pccli vps upgrade-agent`
- DigitalOcean VPS provisioning through `POST /api/vps` with `provider: "digitalocean"`, `region`, and `provider_size`; set `POCKETCARGO_DIGITALOCEAN_TOKEN` on the control plane (the token needs Droplet create/read/delete and Tag create/read access)

The VPS creation form reads DigitalOcean regions, sizes, and defaults from **Settings → Configuration → Providers** (`provider.digitalocean.regions`, `provider.digitalocean.sizes`, `provider.digitalocean.default_region`, `provider.digitalocean.default_size`). Built-in defaults include US West (San Francisco), US East (New York), Singapore, and Europe (Frankfurt, Germany), with 512 MB, 1 GB, and 2 GB Basic shared CPU sizes and Singapore / 1 GB as defaults. Edit the lists in Settings to change the selectable regions, sizes, or defaults; provider API availability still applies.

## Instance create rules
- instance name is normalized to lowercase and validated
- `host_port` is auto-allocated in range `8080-8999` when omitted
- specified `host_port` must be in `8080-8999` and not in use within the same group
- `domain` is optional, normalized to lowercase, and validated when provided

## DNS mode
`create instance` supports DNS mode via global backend env config.

- `POCKETCARGO_DNS_MODE=none|manual|cloudflare` (default `none`)
- `none`:
  - no DNS provider API call
  - no DNS-specific setup is required
- `manual`:
  - no DNS provider API call
  - create does not enforce DNS upsert
- `cloudflare`:
  - `domain` is required on create
  - Cloudflare provider must be configured
  - DNS upsert failure causes create failure

Cloudflare envs:
- `CF_API_TOKEN` (or `CLOUDFLARE_API_TOKEN`)
- `CF_ZONE_ID` (preferred) or `CF_ZONE_NAME`
- `CF_DNS_PROXIED` (`true` by default, set `false` to disable)
- `CF_DNS_TTL` (default `120`)

## Backup runtime
- `POCKETCARGO_BACKUP_ROOT` controls backup output root (default `./pb_backups` for local mode).
- `POCKETCARGO_BACKUP_CONTAINER_DATA_PATHS` controls `docker cp` candidate paths (default `/pb_data:/pb/pb_data`).
- `POCKETCARGO_BACKUP_DRY_RUN=true` enables dry-run backup artifact generation (useful for tests/dev).
- `POCKETCARGO_BACKUP_AGENT_ADMIN_URL` is the control-plane URL reachable from managed hosts.
- `POCKETCARGO_BACKUP_AGENT_HMAC_SECRET` secures backup-agent callback APIs.
- `POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS` optionally accepts the prior
  HMAC secret during rotation; see [HMAC rotation](docs/configuration.md#backup-agent-hmac-rotation).
- Rootless hosts run the agent from the host's pinned `pocketcargo-tools` image.
  Versioned release manifests supply the digest; see [release assets](docs/releases.md).
- Legacy hosts retain the standalone agent installer. It pushes a binary from
  `POCKETCARGO_AGENT_BINARY_PATH`, or downloads `POCKETCARGO_AGENT_DOWNLOAD_URL`
  (release builds default to the matching versioned GitHub release asset).
  `POCKETCARGO_AGENT_CACHE_PATH` overrides that legacy cache path. These settings
  do not override a Rootless host's tools image.
- object storage is configured globally with:
  - `POCKETCARGO_BACKUP_STORAGE_PROVIDER`
  - `POCKETCARGO_BACKUP_STORAGE_BUCKET`
  - `POCKETCARGO_BACKUP_STORAGE_OBJECT_PREFIX`
  - `POCKETCARGO_BACKUP_STORAGE_ENDPOINT`
  - `POCKETCARGO_BACKUP_STORAGE_REGION`
  - `POCKETCARGO_BACKUP_STORAGE_ACCESS_KEY`
  - `POCKETCARGO_BACKUP_STORAGE_SECRET_KEY`
  - `POCKETCARGO_BACKUP_STORAGE_FORCE_PATH_STYLE`

Backup note:
- the backup-agent HMAC secret uses only `POCKETCARGO_BACKUP_AGENT_HMAC_SECRET` and `POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS` as the final env names
- backup-agent object storage should be configured globally on the agent/runtime side
- instance-level backup config should only vary by object path/prefix and runtime metadata
- instances now use host-mounted runtime directories under `/opt/pocketcargo/instances/<instance_id>/`
- `daily_full` is executed by `pocketcargo-agent` on the managed host
- `final backup` runs `daily_full` first, then uploads a separate storage archive and links it back into backup metadata / `storage_snapshots`
- completed `daily_full`, `manual`, and `final_on_stop` backups can all be used as restore sources; `final_on_stop` requires its storage snapshot and archive

## Development
- required env: `POCKETCARGO_MASTER_KEY` or `POCKETCARGO_MASTER_KEY_FILE` (encrypts stored secrets at rest; legacy `POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY` is still accepted)
- application settings can be managed from **Settings → Configuration** in the UI; legacy environment values are imported into SQLite on startup
- see [Configuration and secret storage](docs/configuration.md)
- run tests: `go test ./...`

## Initialization and Commands
PocketCargo now uses the PocketBase cobra command system.

Typical first run:

```bash
go run ./cmd/pocketcargo init --dir ./pb_data
go run ./cmd/pocketcargo serve --dir ./pb_data
```

`init` is interactive and can:
- generate or set `POCKETCARGO_MASTER_KEY` (legacy `POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY` is still accepted)
- configure DNS mode (`none`, `manual`, or `cloudflare`)
- optionally create or update a superuser
- optionally create or update the single PocketCargo user
- optionally reuse the same credentials for superuser and user

Persisted state:
- PocketBase accounts and app data are stored in `pb_data`
- bootstrap configuration (env file path, data dir, HTTP address, master key) stays in the environment / key file
- runtime configuration and secrets are stored in the `app_settings` SQLite collection and managed from **Settings → Configuration**
- override env file path with `POCKETCARGO_ENV_FILE` or `--env-file` on supported setup commands

Direct setup commands are also available:

```bash
go run ./cmd/pocketcargo setup-superuser --dir ./pb_data --email admin@example.com --password 'StrongPass123!'
go run ./cmd/pocketcargo setup-user --dir ./pb_data --email user@example.com --password 'StrongPass123!' --name 'pocketcargo-user'
go run ./cmd/pocketcargo dns-provider none --dir ./pb_data
go run ./cmd/pocketcargo dns-provider manual --dir ./pb_data
go run ./cmd/pocketcargo dns-provider cloudflare --dir ./pb_data --token '<token>' --zone-id '<zone-id>'
```

Notes:
- `serve` stays stateless and only reads the existing `pb_data` and `.env`
- `setup-user` keeps single-user semantics:
  - no existing user: create one
  - exactly one existing user: update it to the provided email/password
  - more than one user: command fails and asks for cleanup first
- superuser is optional for PocketCargo runtime APIs
- local `users` auth is optional; if you later enable OAuth, the first OAuth-created `users` record becomes the single usable PocketCargo account

## Network binding
- backend default bind is `0.0.0.0:8090` (env: `POCKETCARGO_HTTP_ADDR`)
- frontend dev server bind is `0.0.0.0:5173` (Vite)

## Deployment

The release pipeline targets Linux amd64. On a fresh Ubuntu/Debian VPS with systemd,
the recommended installation path is the interactive installer:

```bash
curl -fsSL https://github.com/PocketCargo/pocketcargo/releases/latest/download/install.sh | sudo bash
```

It downloads the latest release and matching UI, verifies checksums, asks for the
HTTPS mode, domain or public URL, initial user and backup retention, then installs
the systemd service, same-origin UI, optional Caddy configuration and daily local
control-plane backup timer. HTTPS choices include Caddy automatic HTTPS (with
Caddy installed and configured automatically), Caddy with a custom certificate,
PocketCargo's built-in automatic/custom HTTPS on ports 80/443, a localhost-only
reverse-proxy mode, and HTTP port 80 for internal/testing use. Use `--dry-run` on
`pocketcargo install` to print the generated configuration without changing the host.
The daily backup archive contains `pb_data/`, `pocketcargo.env` (copied from
`/etc/pocketcargo.env`) and, when configured, `pocketcargo.master.key`. Each
SQLite database is backed up transactionally, but the archive is not a single
point-in-time snapshot across all databases and uploaded files; schedule backups
during low activity and copy archives to protected off-host storage separately.
To restore: stop `pocketcargo.service`, extract the archive into a temporary
directory, copy `pb_data` to `/var/lib/pocketcargo/pb_data` and
`chown -hR pocketcargo:pocketcargo /var/lib/pocketcargo/pb_data` (use `-h` so
symlinks are not dereferenced), install `pocketcargo.env` as
`/etc/pocketcargo.env` (mode 0600), restore `pocketcargo.master.key` to the
absolute path referenced by `POCKETCARGO_MASTER_KEY_FILE`, ensure it is readable
by the `pocketcargo` service account (for example `chown root:pocketcargo` and
mode `0640`), then start `pocketcargo.service`.

For manual or existing deployments, the following options remain available.
The backend can serve the UI same-origin from `POCKETCARGO_UI_DIR` (the installer
sets `/var/lib/pocketcargo/ui` and leaves `pc-config.js` API URL empty). The UI
archive can also still be hosted separately as a static site.
 Versioned PC and agent binaries, a
control-plane image and `pocketcargo-tools` are built together. For a prepared
ordinary Linux account, `pocketcargo host init` uses the binary's release manifest
and pins its tools image digest. See [Rootless setup](docs/rootless-runtime.md),
[DigitalOcean setup](docs/provider-rootless.md) and [release/preview workflow](docs/releases.md).
For source builds, use a private preview or verified local assets. Replace
`<version>` below with a published tag; no `latest` alias is produced.

The UI is distributed separately as `pocketcargo-ui-<version>.zip`. Extract it,
edit `pc-config.js` to point at your HTTPS PC API, and upload the contents to
Cloudflare Pages or another static web server. No Node.js runtime is needed.
See [frontend deployment](docs/frontend-deployment.md).

### Docker Compose

```yaml
# compose.yml
services:
  pocketcargo:
    image: ghcr.io/pocketcargo/pocketcargo:<version>
    ports:
      - "8090:8090"
    volumes:
      - pocketcargo-data:/pb/pb_data
    env_file: .env
    restart: unless-stopped
volumes:
  pocketcargo-data:
```

Minimum `.env` for Docker Compose:

```env
POCKETCARGO_MASTER_KEY=<output of: openssl rand -hex 32>
POCKETCARGO_BACKUP_AGENT_ADMIN_URL=http://<this-host-ip>:8090
```

The backup-agent HMAC secret, object storage credentials, provider tokens and other runtime settings can be saved from **Settings → Configuration** (or supplied as legacy env values and imported on first start).

The named volume inherits the image's UID/GID 65532 data-directory ownership.
If using a bind mount instead, prepare its ownership for that container identity
first (Rootless Docker uses subordinate UID mappings, not host UID 65532).

First-time setup (creates the single PC user; a superuser is optional):

```bash
docker compose run --rm pocketcargo setup-user --dir /pb/pb_data --email you@example.com --password 'choose-a-strong-password'
docker compose up -d
```

### systemd

Download the binary for your platform from the [PocketCargo releases page](https://github.com/pocketcargo/pocketcargo/releases), then:

```bash
# Install binary
sudo install -m 755 pocketcargo /usr/local/bin/pocketcargo

# Create data directory
sudo mkdir -p /var/lib/pocketcargo/pb_data
sudo chown pocketcargo:pocketcargo /var/lib/pocketcargo

# Create env file
sudo tee /etc/pocketcargo.env > /dev/null <<EOF
POCKETCARGO_MASTER_KEY=<output of: openssl rand -hex 32>
POCKETCARGO_BACKUP_AGENT_ADMIN_URL=http://127.0.0.1:8090
EOF
sudo chmod 600 /etc/pocketcargo.env
```

```ini
# /etc/systemd/system/pocketcargo.service
[Unit]
Description=PocketCargo
After=network.target

[Service]
Type=simple
User=pocketcargo
EnvironmentFile=/etc/pocketcargo.env
ExecStart=/usr/local/bin/pocketcargo serve --dir /var/lib/pocketcargo/pb_data
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now pocketcargo
```

## Troubleshooting

**Port already in use on startup**

```
listen tcp 0.0.0.0:8090: bind: address already in use
```

Change the bind address: `POCKETCARGO_HTTP_ADDR=0.0.0.0:9090` or stop the conflicting process.

**SSH host-key mismatch after reprovisioning**

```
ssh host key mismatch for host <id>: stored=SHA256:... got=SHA256:...
```

The host was reprovisioned and got a new SSH host key. Clear the stored fingerprint via the API or PocketBase admin UI (`hosts` collection → `host_key_fingerprint` field), then re-bootstrap the host.

**Backup-agent HMAC errors (401 Invalid signature)**

- Ensure the backup-agent HMAC secret is identical on both the control plane (Settings → Configuration or legacy `POCKETCARGO_BACKUP_AGENT_HMAC_SECRET`) and all managed agents.
- During rotation, the control plane also accepts the previous secret. Apply the new configuration to each running host from the VPS detail page **Sync agent** button or `pccli vps sync-agent <vps-id>`; see [HMAC rotation](docs/configuration.md#backup-agent-hmac-rotation).
- Agents derive a per-worker key from the master secret via HKDF; both sides must run the same binary version.
- Check clock drift: requests older than 30 seconds are rejected. Use NTP on both the control plane and managed hosts.

**Task interrupted by a server restart**

The task executor recovers tasks left in `running` by a previous process and queues them again on startup. If a task keeps failing, inspect its error message and retry the operation; do not edit task rows manually.

## License

PocketCargo is licensed under the MIT License. See [LICENSE](./LICENSE) and [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md).

## Community

- [Code of Conduct](./CODE_OF_CONDUCT.md)
- [Changelog](./CHANGELOG.md)
- [Contributing](./CONTRIBUTING.md)
- [Security Policy](./SECURITY.md)
