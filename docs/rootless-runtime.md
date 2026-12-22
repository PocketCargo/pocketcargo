# Rootless runtime

Rootless runtime is supported on prepared Linux hosts. Prepared hosts can be
attached through the local/SSH UI and API. Administrator preparation and
ordinary-user initialization are separate CLI steps. New DigitalOcean hosts use
first-boot administrator preparation followed by ordinary-owner SSH
initialization. See [DigitalOcean setup](provider-rootless.md) for
checksum-pinned installation assets. Existing legacy hosts keep their current
workflow.

## Inspect an existing host

```sh
pocketcargo host doctor
pocketcargo host doctor --address your-host --port 22 --user pcops \
  --identity /path/to/private-key --fingerprint SHA256:expected-host-fingerprint
```

Local inspection requires Linux and runs as the current ordinary account. SSH
inspection requires a private key file; its content is never printed. If the
fingerprint is omitted, the first observed fingerprint is included in the report.
Verify that fingerprint before using it for subsequent connections.

The command bypasses application startup, `.env` loading and the PocketBase
control database. It does not install packages, create directories, start services,
change Docker contexts or attach the host. It returns JSON and exits nonzero for
failed prerequisites. `runtime_available` means these prerequisite checks passed;
it does not certify agent readiness, UID mapping coverage or resource enforcement.

Checks include the account's identity and privileged group membership, socket
ownership, the daemon's rootless security option, cgroup v2/systemd, user lingering
and an enabled Docker user service. Group membership checks do not audit every
possible sudoers rule or other administrator entitlement.

The proposed profile uses account-local instance/config/state paths and an explicit
`/run/user/<uid>/docker.sock`. Profiles contain no credentials. Migration v19 adds
an optional `hosts.runtime_profile`; existing records retain no profile. The HTTP
host API does not accept arbitrary profiles. The container agent and backup/restore task adapters now use the explicit profile.
The older standalone backupexec adapter remains unavailable for profiled hosts.

## Agent process mode

Set this field in the backup agent's global JSON configuration:

```json
{
  "litestream_mode": "process"
}
```

This is a fragment to merge into a complete existing configuration, including
admin/HMAC, storage, instance directory and a writable `state_dir`. Omitting the
field preserves the legacy `systemd` mode. Switching modes requires an agent
restart and explicit cleanup of any old systemd units; process mode does not
attempt to control host system services.

In process mode, the agent requires `litestream` and `sqlite3` in its PATH and
runs as the container's configured identity. Leave instance `runtime_user` empty;
the agent does not use sudo or recursively chown application data. The container
needs the mapped data mounts and permissions described in the runtime design.

The agent starts one Litestream child per streaming instance, retains it across
unchanged heartbeats/reloads, restarts it with backoff after exit, and sends SIGTERM
on removal, reconfiguration or agent shutdown. After a ten second grace period an
unresponsive child is killed. Credentials come from effective storage configuration
via the child environment; unrelated inherited AWS settings are removed. Child
output is discarded to avoid logging credentials printed by upstream tools;
unexpected exits are logged without child diagnostics.

The runtime image is published with `v0.1.0`, and the container
agent/backup/restore chain was verified on an isolated Linux host. A persisted
image UID/GID contract is still a later phase. DigitalOcean provisioning resolves
versioned release assets by default, with an operator-supplied bootstrap manifest
available for private/offline use. Live provider acceptance is tracked separately
from isolated host tests. Cold installation and ordinary-user attach/lifecycle
were validated on Ubuntu 24.04 amd64 using the public `v0.1.0` assets. The complete
ordinary-user attach/backup/restore chain was validated earlier on Ubuntu 26.04
amd64; the full backup/restore matrix was not repeated on the 24.04 `v0.1.0`
acceptance host. A real DigitalOcean `ubuntu-24-04-x64` Droplet is validated
through first boot, ordinary-user initialization, agent readiness and deletion;
the full application and backup matrix was not repeated there. Other
architectures and machine-reboot recovery have not been exercised in this
acceptance run.

## Mapped data and instance execution

A profiled host must specify an immutable `tools_image`: a registry image with an
`@sha256:` digest, or a local `sha256:` image ID for an explicitly prepared host.
Mutable tools tags are rejected. `Dockerfile.runtime` packages the Linux agent,
a separately checksum-verified Litestream binary, sqlite3 and filesystem tools;
the release workflow builds and smoke-tests it before publication as
`ghcr.io/pocketcargo/pocketcargo-tools:<version>`. Installation uses its digest,
not the version tag. See [releases](releases.md).

Data helpers run in the same Rootless mapping as applications. They mount only
`instance_root`, use a read-only root filesystem, no network, no Docker socket,
`cap-drop ALL`, and the namespace capabilities `DAC_OVERRIDE`, `CHOWN`, `FOWNER`.
The profile must not put the owner's home or runtime configuration/state inside
that mount. The host root must be canonical, without symlink ancestors, and owned
by the runtime account. File contents travel through stdin and atomic private
files; paths must stay under the instance root.

Artifact materialization, generation seeding, storage extraction, stopped release
copies and pruning use this adapter. Docker lifecycle operations run separately on
the explicit host socket. Release copies preserve mapped ownership/modes and use
SQLite's backup API; the backup file regains the source ownership and mode.

Instance start resolves an immutable image ID, selects mounts through the host
layout and prepares only the active working data. A nonzero image USER currently
requires explicit numeric `uid:gid`; named users and a nonzero UID without a group
are rejected before data ownership changes. The image's USER is not overridden.
An unmapped UID/GID fails preparation. The image ownership contract and catalog
metadata will be extended in a later phase.

Working data and writable migration directories are prepared for that identity.
Hooks mount read-only. Restart, stop, logs and removal use the same daemon and
verify PocketCargo ownership labels. Reusing a container also checks its image,
mounts and port; a stale container cannot silently run with a different layout.
Removal is idempotent. Use the attachment workflow below instead of writing a doctor report
directly into PocketBase.

## Container agent and backup/restore

For a prepared profiled host, the internal agent installer uses the pinned tools
image instead of a downloaded binary or systemd service. It runs as namespace UID
0 with only `DAC_OVERRIDE`, a read-only root filesystem, a small `/tmp` tmpfs and
three explicit mounts: instance data, read-only configuration, writable state. It
has no Docker socket, host network or host PID namespace. Configuration/state/data
roots must be separate and must not expose the account's home, SSH/AWS/Docker
credentials or runtime socket. Existing incompatible container layouts are rejected.

Global and per-instance configurations are atomic owner files with mode 0600;
credentials are not passed in Docker command arguments. A random revision is
acknowledged in a private state file after the agent loads the configuration.
Sync and removal wait for this acknowledgement. It confirms configuration loading,
not application health or successful replication.

The controller pauses streaming when an instance is stopped and resumes it after
start/restart. The agent waits for the application to create a nonempty database,
so it does not create the application's initial DB as namespace UID 0. Litestream
metadata is separated by generation ID. Daily backups refuse a missing source DB.
One-shot backups execute inside the agent container and report through the normal
HMAC API. Storage archives resolve the current storage snapshot, including when it
is mounted separately from the database generation.

Restore tasks reserve fresh generation/snapshot IDs, stage the DB and local files,
check SQLite integrity, then atomically commit resource records, data pointers, a
new container identity and the task's committed marker. Failures before commit
remove only those reserved directories. A retry after commit only resynchronizes
the agent. The previous data directories stay intact. Instances remain stopped
until explicitly started; application health checks are still not automatic.

Streaming restore uses the selected source generation's bucket/object prefix;
when the prefix is absent it derives the prefix from that source generation ID.
A missing replica fails restoration. Streaming restore keeps the target's current
attachments; backup restore replaces attachments only when the selected backup
includes a storage archive. `final_on_stop` backups must include both their
storage snapshot and archive. Storage archives must contain `storage/` entries
and cannot contain traversal, absolute paths, links, special files or special
permission bits.

An opt-in Linux suite has verified the native controller, task/API path, container
agent, real HMAC reports and an isolated Backblaze S3 prefix, including daily/final
backups, DB/storage restore and streaming pause/resume/restore. Administrator
preparation, ordinary-user initialization, host attachment and DigitalOcean
bootstrap are implemented and documented separately; the opt-in suite is not a
full browser or provider E2E acceptance run.


## Prepare and attach a host

The supported administrator preparation target is Ubuntu 24.04/26.04 with systemd
and cgroup v2. Review the script first, then run it once with administrator rights:

```sh
pocketcargo host install --user pcops --public-key-file /path/to/operator.pub --dry-run
sudo pocketcargo host install --user pcops --public-key-file /path/to/operator.pub
```

Preparation also persists `net.ipv4.ip_unprivileged_port_start=80` so the
rootless Traefik ingress proxy can publish ports 80 and 443. Existing hosts
prepared before this value was added need an administrator to apply the sysctl
before using instance ingress.

Preparation installs user-namespace/network dependencies, creates the dedicated
account if needed, checks subordinate UID/GID ranges, and enables its lingering
user manager. It preserves existing SSH keys and rejects privileged existing
accounts. It does not install or reconfigure the system Docker daemon, grant sudo,
change SSH ports or alter Caddy. Unreadable or retired SSH host keys only warn
when printing fingerprints; they do not fail completed preparation. Existing accounts without suitable non-overlapping
subordinate ranges need explicit administrator repair.

Log in as the ordinary account. With a released Linux amd64 binary:

```sh
pocketcargo host init
# Or choose an exact release / a trusted local or HTTPS manifest:
pocketcargo host init --release v1.2.3
pocketcargo host init --release-manifest /path/to/pocketcargo-install-linux-amd64.json
```

The initializer verifies archive SHA256 values, installs Rootless Docker when
needed, and pulls the manifest's immutable tools digest (or loads its verified
preview archive). It uses a private content-addressed cache. An existing saved
runtime keeps its tools pin and reuses Docker on repeated `init`, even after the
PC binary changes; a different tools pin is rejected. Repeating `host init` is
not an agent upgrade mechanism; use the explicit upgrade workflow below. A
broken existing installation requires explicit repair. No `latest` fallback or
registry credential forwarding is provided.

For offline installation, the original explicit-bundle path remains available.
Supply Docker static and rootless extras archives with independently verified
checksums:

```sh
pocketcargo host init \
  --docker-archive /path/to/docker.tgz --docker-sha256 VERIFIED_SHA256 \
  --rootless-archive /path/to/docker-rootless-extras.tgz --rootless-sha256 VERIFIED_SHA256 \
  --tools-image ghcr.io/pocketcargo/pocketcargo-tools@sha256:VERIFIED_IMAGE_DIGEST
```

Both archives must match the host architecture. Initialization uses the packaged
AppArmor-profiled `/usr/bin/rootlesskit`, installs Docker binaries under the owner's
home, and invokes Docker's user setup tool without sudo. It never overwrites an
existing broken Docker CLI; an incomplete installation needs explicit inspection
and repair. On an already working Rootless installation, `host init --tools-image
<immutable-reference>` only writes a private `~/.config/pocketcargo/runtime.json`
manifest. Repeating it reuses the daemon. The tools image must already be available
on this daemon for this manual path. Release-based init prepares it automatically.

### Controller-managed bootstrap

The **Add host → Initialize a new server** flow can prepare a fresh VPS from
its initial administrator password or private key. The controller connects over
SSH, records or verifies the host fingerprint, installs the release binary, runs
`host install`, generates a dedicated `pcops` key, runs `host init`, and then
attaches the host. The tools image is resolved from the controller's release
manifest; the UI does not ask for a digest.

By default the controller replaces the initial credentials with its generated
runtime-owner key and a recovery password, then disables password and root SSH.
The generated public/private key and recovery password are available from
`GET /api/vps/{id}/credentials` (authenticated; responses are `no-store`). The
initial credentials are not retained after successful
bootstrap. The local **Prepare this machine** option uses a local administrator
SSH login to create the same separate `pcops` runtime; it does not use the
control-plane service account as the runtime owner.

The attach API remains available for existing hosts and automation, but the
Add host UI no longer exposes a separate “attach prepared host” mode. Existing
hosts can still use the attach and retry endpoints. Local mode requires the
control-plane process account to already have a prepared Rootless runtime.

The API routes are `POST /api/vps/bootstrap` (fresh server),
`POST /api/vps/attach/doctor` (read-only), `POST /api/vps/attach`,
`POST /api/vps/{id}/retry-attach`, `POST /api/vps/{id}/sync-agent`,
`POST /api/vps/{id}/upgrade-agent`, and `GET /api/vps/{id}/credentials`.
Legacy non-provider `POST /api/vps` creation was removed; that route now
requires a cloud provider (currently DigitalOcean).

Attach discovers the runtime through the explicit owner socket and optional local
manifest, saves the profile, and installs the container agent. It marks the host
running only after the agent acknowledges its configuration. That acknowledgement
does not verify callback reachability, storage credentials or application health.
SSH credentials stay on the host record, not the provision task payload. Machine
identity plus runtime owner detects local/SSH aliases. A private host binding also
prevents another control plane from overwriting an existing agent configuration.

A failed attachment can be retried from its detail page after repairing the host.
Detaching requires no live instances and removes this host's agent/configuration
secrets; it preserves Docker, the owner account, manifest, application data and
recovery state. Existing legacy records remain legacy through migration v20;
there is no automatic Rootless conversion.

## Explicit agent/runtime tools upgrade

Upgrading a host is an explicit, opt-in task rather than an automatic effect of
changing the controller binary or running `host init`. The VPS detail page
**Upgrade agent** button, `pccli vps upgrade-agent <vpsId> [--release <version>]`,
and `POST /api/vps/{id}/upgrade-agent` queue an `upgrade_agent` task. The
request body may contain an optional semantic `release`; otherwise the
controller resolves its configured/current release manifest. The UI never asks
for an editable tools digest; `GET /api/vps/{id}` exposes
`runtime_tools_image` read-only.

The task is allowed only for a running rootless VPS with a pinned tools image
and no other pending/running host or group tasks; duplicate or concurrent
upgrade requests return `409 Conflict`. Execution:

1. Resolves the release manifest again and verifies its `tools_image` still
   matches the digest recorded when the task was queued.
2. Verifies the existing backup agent is healthy and running the recorded pin.
3. Ensures the target immutable image is available in the host's rootless
   Docker daemon by pulling a registry digest or streaming a verified release
   tools archive to `docker load`.
4. Recreates the agent container with the target image while preserving its
   mounted instance/config/state directories and `--restart always` policy,
   then waits for the agent's configuration acknowledgement.
5. Atomically updates `~/.config/pocketcargo/runtime.json` and the saved host
   `runtime_profile.tools_image` in the database.

Before mutating the container, the controller writes a private
`upgrade-state.json` marker under the host config root recording the previous
and target pins. If the controller process is interrupted between container
replacement and database pin persistence, a retry of the same task resumes the
recorded target instead of failing the healthy-check against the old pin; the
marker is cleared after success or a successful rollback. If container
installation, manifest writing, or pin persistence fails, the controller
recreates the previous agent container and restores the previous runtime
manifest. Rootless Docker binaries and the base runtime bundle are not replaced
by this task; they continue to come from `host init`. `sync-agent` is rejected
while an upgrade task is pending or running. Use matching controller and
agent/tools releases, and schedule the upgrade away from active backup windows.

## Task observability

`GET /api/tasks` lists the authenticated owner's tasks (optionally filtered by
`status`, `type`, `instance_id`, `group_id`/`vps_id`, `host_id`, and `limit`)
and `GET /api/tasks/{id}` returns one task. Responses include timing, retry and
error metadata while deliberately omitting task payloads, worker IDs, and
idempotency keys. The web UI exposes this under **Tasks**, and
`pccli tasks list|get` mirrors the API. Task actions that collide with an
already active instance task, release task, or stale instance snapshot now
return `409 Conflict` instead of a generic server error.

## Requested backups and matching agent versions

Controller-triggered backups allocate a backup record before execution. The
controller passes its backup ID, task ID and type (`manual`, `final_on_stop` or
`daily_full`) to the one-shot agent command. HMAC reports update that exact record;
they cannot replace a completed artifact or change its instance, generation, type
or task association. Retries reuse a successfully uploaded database snapshot.
Every upload attempt for a requested backup stays under that backup's object
prefix; cleanup removes the whole prefix, so an uploaded attempt whose completion
report was lost does not survive a later retry and purge.
Cron backups keep their independent `daily_full` records and retention policy.
Manual/final backups are excluded from daily retention. Task-linked daily backups
are held while the task is pending or running.

Pending/running controller backup tasks block conflicting instance changes.
Backup completion updates its result message without restoring an old release,
data pointer or runtime status over a newer operation.

Use matching controller and agent/tools releases. Development agents that predate
the `-backup-id`, `-backup-task-id` and `-backup-type` options must be updated before
using controller-triggered backups with this protocol. An old agent rejects these
options; the controller does not fall back to matching the newest daily backup.
Existing runtime tools pins are not upgraded automatically; use the explicit
agent/runtime upgrade workflow above before relying on a protocol that requires
matching controller and agent versions. Existing unassociated backup records
are not automatically reclassified.
