# Changelog

All notable changes to PocketCargo are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.3.1] - 2026-12-29

### Fixed

- `install.sh` no longer replaces the shell's stdin when invoked through a pipe
  (`curl ... | sudo bash`). The Go installer now receives `/dev/tty` explicitly,
  so bash continues reading the script while interactive prompts work.
- The control-plane backup script now exits successfully after cleanup when
  optional staging variables are empty, so the systemd backup unit no longer
  reports failure after creating a valid archive.

## [0.3.0] - 2026-12-29

### Removed

- Removed legacy non-provider VPS creation through `POST /api/vps`. Use
  `POST /api/vps/bootstrap` or `POST /api/vps/attach` for self-managed hosts,
  or specify a cloud provider.

### Fixed

- Hardened the control-plane installer: preserve existing Caddy sites via a
  managed import block, validate existing users/master keys and custom TLS
  pairs, roll back managed files and service/timer state on failure, reject
  symlinked managed paths, use transactional SQLite backup snapshots with
  atomic archives and configured key-file backups, enforce UI archive size
  limits, and fix same-origin cache headers and non-interactive prompt handling.
  SQLite inspection and backups avoid root-owned WAL/SHM sidecars, backup
  ownership changes do not dereference symlinks, master-key files must be
  readable by the service account, and install health checks validate
  `go-auto` redirects and custom TLS endpoints.
- Conflicting instance actions caused by an active instance/release task now
  return `409 Conflict` instead of `500 Internal Server Error`; internal
  transaction failures in image release, backup queue, and instance mutation
  handlers now return `500` instead of being mislabeled as conflicts.
- Rootless backup agent containers now use `--restart always` and existing
  containers are updated during install or configuration sync, so the agent
  recovers after a host reboot instead of exiting during shutdown.


### Added

- Interactive control-plane installer: the thin `install.sh` release asset
  downloads the latest matching binary/UI release with checksum verification and
  runs `pocketcargo install`. It configures a dedicated systemd service, same-origin
  UI serving (`POCKETCARGO_UI_DIR`), optional Caddy automation or built-in
  HTTPS/HTTP modes, custom certificate support (`POCKETCARGO_TLS_CERT_FILE` /
  `POCKETCARGO_TLS_KEY_FILE`), initial user creation, firewall prompts, and a
  daily local control-plane backup timer/retention.
- `setup-user` and `setup-superuser` accept `--password-stdin` to avoid putting
  passwords in process arguments.
- Task observability: `GET /api/tasks` (owner-scoped, filterable by status,
  type, instance, VPS/group and host) and `GET /api/tasks/{id}` return task
  metadata without task payloads or idempotency keys. The web UI adds a
  **Tasks** list/detail page and `pccli tasks list|get` exposes the same API.
- Explicit backup-agent/runtime tools upgrade: `POST /api/vps/{id}/upgrade-agent`
  queues an `upgrade_agent` task for a running rootless host, with UI and
  `pccli vps upgrade-agent` entry points. The controller resolves the target
  release manifest, verifies the pinned tools image (pulling by digest or
  loading a verified archive), recreates the agent container, updates the
  runtime manifest and host pin, and rolls back the container and manifest on
  failure. An on-host upgrade marker lets an interrupted task retry resume the
  recorded target safely, and the pin is only copied into the caller after the
  database transaction commits. Concurrent host tasks, duplicate targets, and
  `sync-agent` during an upgrade are rejected with 409.
- Master-key rotation with `POCKETCARGO_MASTER_KEY_PREVIOUS` now re-encrypts
  matching stored settings, host SSH secrets, secret environment values and
  instance origin TLS keys with the active key during startup.
- Backup-agent HMAC secret rotation accepts both the current secret and an
  optional previous secret. Replacing the current secret automatically keeps
  the prior value as `backup.hmac_secret_previous` until it is cleared, so
  agents can be refreshed gradually without downtime. Running hosts can be
  refreshed directly with the VPS **Sync agent** action / `POST
  /api/vps/{id}/sync-agent` without restarting instances. Legacy agents now
  refresh their global configuration on instance config sync.

## [0.2.0] - 2026-12-20

### Added

- Controller-managed bootstrap for fresh SSH hosts, with initial password or
  private key, generated runtime-owner credentials, optional credential
  rotation, and a separate local-machine preparation option.
- Generated SSH public keys and recovery passwords are available from the
  authenticated host credentials endpoint.
- Installation configuration can be stored in the `app_settings` SQLite
  collection and managed from **Settings → Configuration**. Secret values are
  encrypted with the master key and redacted from API responses.
- The **Settings → Images** page can refresh available semantic-version tags
  from a public container registry and add missing versions to the catalog.
  Existing instances and releases remain pinned to their saved image until an
  explicit release draft is published.
- Configuration settings are grouped into per-section pages, and DigitalOcean
  regions, sizes, and defaults are editable from **Settings → Configuration →
  Providers** instead of requiring a frontend rebuild.
- Traefik ingress on rootless hosts with automatic instance default domains,
  custom domains, Cloudflare DNS-01, HTTP-01, and uploaded Origin Certificates,
  including managed DNS record cleanup and ingress TLS controls in the instance UI.
- Soft-deleted instances and VPS records are hidden from default lists, have
  their names released for reuse, and can be inspected with `include_deleted=1`
  or purged permanently from the UI.

### Changed

- The host attach UI no longer asks users to enter a pinned runtime tools image;
  the controller resolves it from the release manifest and the host runtime
  manifest.
- Removed the “Attach a prepared host” mode from the Add host UI. The attach API
  remains available for existing hosts and automation.
- Changed the default PocketBase application image to
  `ghcr.io/pocketcargo/pocketbase:v0.40.6`, built from the official upstream
  PocketBase release instead of a third-party image.
- Secret encryption now uses purpose-bound AES-256-GCM v2 ciphertext derived
  from `POCKETCARGO_MASTER_KEY`/`POCKETCARGO_MASTER_KEY_FILE`; legacy `enc:v1`
  values remain readable and are upgraded on startup. Host SSH private keys
  are encrypted at rest as well.
- Legacy environment configuration is imported into the database on startup
  when a setting has no stored row; stored values take precedence.

### Fixed

- VPS setup failures are returned by the API and displayed on VPS list/detail
  pages, with automatic refresh while provisioning or deleting.
- Purging retained instances after completed VPS teardown removes metadata and
  backup records without contacting the deleted host.
- Host preparation configures `net.ipv4.ip_unprivileged_port_start=80` so
  rootless Traefik can bind ports 80/443.

## [0.1.0] - 2026-12-02

First public release.

### Added

- Single-user control plane for managing Linux hosts and PocketBase instances.
- Ordinary-user Rootless host preparation and attachment, including local and
  SSH workflows.
- DigitalOcean host provisioning with a Rootless first-boot bootstrap.
- Custom PocketBase application image catalog and release-time image pinning.
- Instance lifecycle, deployment versioning, rollback, and retention.
- Manual, daily, final, and streaming backup and restore workflows.
- Standalone static UI distribution with runtime API configuration.

### Fixed

- Completed `manual` and `final_on_stop` backups can be restored through the
  API and UI, not only `daily_full` backups.
- `final_on_stop` restores require their storage snapshot and archive.
- Backup cleanup removes every upload attempt for a requested backup, including
  attempts whose completion report was lost before a retry succeeded.
- Instance preflight warning messages are emitted in English.
