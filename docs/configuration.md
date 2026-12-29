# Configuration and secret storage

PocketCargo keeps only bootstrap configuration in the environment:

- `POCKETCARGO_ENV_FILE`
- `POCKETCARGO_DATA_DIR`
- `POCKETCARGO_HTTP_ADDR`
- `POCKETCARGO_UI_DIR` (optional static UI directory for same-origin deployments)
- `POCKETCARGO_TLS_CERT_FILE` / `POCKETCARGO_TLS_KEY_FILE` (optional custom
  certificate pair for PocketCargo's built-in HTTPS listener)
- `POCKETCARGO_MASTER_KEY`, `POCKETCARGO_MASTER_KEY_FILE`, or the legacy
  `POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY`
- development/deployment switches such as `POCKETCARGO_BACKUP_DRY_RUN` and
  `POCKETCARGO_LOCAL_NO_SUDO`

Other installation settings are stored in the `app_settings` SQLite collection
and can be managed from **Settings → Configuration** in the web UI. Existing
environment values are imported into the database on first startup when no row
exists; database rows take precedence afterward.

## Managed settings

The settings page is split by section (DNS, Ingress, Backups, Providers,
Runtime, Release & bootstrap, SSH timeouts, CLI login). It exposes provider
tokens and DigitalOcean region/size presets, backup storage/agent
configuration, Traefik ingress options, runtime defaults, release/bootstrap
assets, SSH timeouts, and CLI login options. The API is:

- `GET /api/settings/config` — returns setting metadata, non-secret values, and
  secret `configured` status; secret values are never returned.
- `PUT /api/settings/config` — accepts `{ "values": {...}, "clear": [...] }`.
  Blank secret fields are left unchanged; use `clear` to remove a stored secret.

The PocketBase collection API is locked; access is only through the
authenticated settings endpoint.

## Secret encryption

- Non-secret settings are stored as text in `app_settings.value`.
- Secret settings are encrypted before storage in `app_settings.secret_value`
  using AES-256-GCM with a random nonce.
- A key is derived for each setting with HKDF-SHA256 from the installation
  master key, using the setting key as binding/AAD. Host SSH keys/passwords and
  secret instance environment variables use purpose-specific derived keys too.
- Uploaded instance origin certificates are stored in the instance record; the
  private key is encrypted with a purpose-specific derived key (`instance-domain`)
  and is never returned by the API.
- Ciphertexts use `enc:v2:<key-id>:<payload>`. Legacy `enc:v1:` values remain
  readable with `POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY` and are upgraded to
  v2 on startup when that key is present.
- The master key must stay outside untrusted database copies. Losing it makes
  stored secrets unrecoverable. For production, prefer a key file via
  `POCKETCARGO_MASTER_KEY_FILE` (an absolute path outside `/root`, `/home`, and
  `/run/user`, because the systemd unit sets `ProtectHome=true`). The file must
  be readable by the `pocketcargo` service account: use owner
  `root:pocketcargo` mode `0640`, or owner `pocketcargo` mode `0600`. Keep a
  protected offline backup. The installer's root-only periodic backup archives
  `pb_data` together with `pocketcargo.env` (from `/etc/pocketcargo.env`) and
  `pocketcargo.master.key` when a key file is configured, so protect the backup
  archive as sensitive material. Each SQLite database is backed up
  transactionally, but the archive is not a single atomic snapshot across all
  databases and uploaded files. Restore ownership of `pb_data` with
  `chown -hR pocketcargo:pocketcargo` (without dereferencing symlinks) and make
  the restored key file readable by the service account after extracting a
  backup.
- Master key rotation: set the new `POCKETCARGO_MASTER_KEY` and list retired
  keys in `POCKETCARGO_MASTER_KEY_PREVIOUS` (comma separated). On startup,
  stored settings, host keys/passwords, secret environment values and origin
  TLS keys encrypted with a previous key are re-encrypted with the current key;
  remove the previous keys after startup completes and verify access.

The SQLite file itself is not encrypted; field-level encryption protects secret
values in database copies and backups, while full-disk protection (for example
LUKS) remains an optional deployment-level control.

## Backup-agent HMAC rotation

Backup agents sign every callback request with a per-worker key derived via
HKDF-SHA256 from the shared HMAC secret. Two settings support zero-downtime
rotation:

- `backup.hmac_secret` (current): written to agents and used by them to sign.
- `backup.hmac_secret_previous` (previous): optional; the server accepts
  signatures derived from either the current or previous secret.

When `backup.hmac_secret` is changed from the UI/API without explicitly setting
or clearing `backup.hmac_secret_previous`, PocketCargo automatically stores the
prior current secret as the previous secret. Rotate in this order:

1. Set a new `backup.hmac_secret`. Existing agents continue signing with the
   old secret, which is accepted as the previous secret.
2. Push the new configuration to each running host agent by clicking **Sync
   agent** on the VPS detail page or running
   `pccli vps sync-agent <vps-id>`. This rewrites the host's global agent
   configuration and waits for the agent to acknowledge it, without restarting
   any instance.
3. After every managed host has reported a successful agent sync and backups
   succeed, clear `backup.hmac_secret_previous`. Old signatures are then
   rejected.

Do not clear `backup.hmac_secret_previous` until all managed hosts have picked
up the new current secret. The legacy environment names
`POCKETCARGO_BACKUP_AGENT_HMAC_SECRET` and
`POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS` are imported on first startup
like other legacy settings.

## Instance ingress and domains

PocketCargo prepares a Traefik reverse proxy (`pc-traefik`) in the host's
rootless Docker runtime and attaches instances with domains to the shared
`pc-public` Docker network using Traefik labels. Host preparation sets
`net.ipv4.ip_unprivileged_port_start=80` so the rootless proxy can bind ports
80 and 443. Existing hosts prepared before this requirement need the sysctl
applied by an administrator.

Domain behavior depends on the configured Cloudflare DNS settings:

- With a writable Cloudflare token and an accessible zone, instance A records
  are managed by the control plane. When `ingress.base_domain` is configured,
  new instances also receive `<instance-id>.<base_domain>` and use Traefik
  DNS-01. Custom domains use DNS-01 too, whether Cloudflare Proxy is on or off
  (use Full (strict) when proxied). Managed records are removed when the
  instance is deleted or its domain changes. With Cloudflare Proxy enabled,
  the generated hostname must also be covered by the zone's Cloudflare edge
  certificate: Universal SSL only covers `example.com` and `*.example.com`, so
  a base like `dev.example.com` produces two-level hostnames that require
  Total TLS or Advanced Certificate Manager.
- Without a token or zone permission, no automatic default subdomain is
  generated. Custom domains are still routed through Traefik: point DNS at the
  host manually and choose HTTP-01 for DNS-only access, or upload a Cloudflare
  Origin Certificate and use `origin` mode for proxied access behind Full
  (strict).
- Explicit `dns01` mode requires a Cloudflare token that can manage the domain,
  and explicit `origin` mode requires an uploaded certificate/key pair covering
  the domain. Domain and certificate changes apply the next time the instance
  starts or restarts.
