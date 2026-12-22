# DigitalOcean Rootless provisioning

New DigitalOcean hosts created through `POST /api/vps` use `provider_rootless`.
`POST /api/vps` now requires a provider; legacy non-provider SSH/local host
creation was removed. Use `POST /api/vps/bootstrap` or `POST /api/vps/attach`
for self-managed hosts. Existing hosts keep their recorded setup mode and are
not converted.

## Installation assets

Configure `POCKETCARGO_DIGITALOCEAN_TOKEN` and the backup-agent admin URL/HMAC
secret before creating a provider host. A released controller automatically reads
its matching `pocketcargo-install-linux-amd64.json`, verifies and caches the Linux
binary and Docker bundles, then snapshots their paths, checksums, recovery URLs
and immutable tools digest before the provider request. Assets must be anonymously
accessible; development builds need an explicit release/manifest. See
[release assets and private previews](releases.md).

Optional overrides are `POCKETCARGO_BOOTSTRAP_RELEASE`,
`POCKETCARGO_RELEASE_MANIFEST`, `POCKETCARGO_RELEASE_MANIFEST_SHA256`,
`POCKETCARGO_RELEASE_CACHE_DIR` and `POCKETCARGO_RUNTIME_OWNER` (default `pcops`).
Existing provider records keep their saved installation snapshot across controller
upgrades and retries. Missing/corrupt release cache entries are downloaded again
from that snapshot's URLs and checked against the original hashes.

For offline assets or private previews, set
`POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST` to an operator-owned local JSON file.
This takes precedence over release resolution. Version 1 supports Ubuntu hosts
with a Linux amd64 PocketCargo binary and Docker bundles:

```json
{
  "version": 1,
  "architecture": "amd64",
  "owner": "pcops",
  "binary": { "path": "./pocketcargo-linux-amd64", "sha256": "<64 lowercase hex characters>" },
  "docker": { "path": "./docker.tgz", "sha256": "<64 lowercase hex characters>" },
  "rootless": { "path": "./docker-rootless-extras.tgz", "sha256": "<64 lowercase hex characters>" },
  "tools_image": "ghcr.io/pocketcargo/pocketcargo-tools@sha256:<64 lowercase hex characters>"
}
```

Relative paths resolve against the manifest directory. Build the target binary
from the corresponding PocketCargo version, for example:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o pocketcargo-linux-amd64 ./cmd/pocketcargo
```

Obtain Docker static/rootless archives for that architecture and independently
verify their upstream checksums. The manifest pins the exact local files; it does
not establish the authenticity of files obtained from an untrusted source.

Tools images are published for `v0.1.0`. For offline or private-preview
provisioning, an optional `tools_archive` object with the same `path`/`sha256`
fields can still provide a `docker save` archive. In this case `tools_image` may
be the local `sha256:` image ID contained in that archive. The controller
checks every asset's regular-file status, checksum and size before saving a new
provider host; the executable must also be an amd64 ELF file. Bootstrap assets
are not HTTP API inputs. No private registry authentication is provided.

The release workflow builds these assets and the tools image together. It does
not download an unversioned installer or fall back to rootful Docker. Local-only
offline snapshots have no recovery URLs: keep those files available for retries.

## First boot and ordinary-user handoff

1. The API saves a dedicated account's generated SSH key and a snapshot of the
   validated manifest, then queues a task containing no credentials.
2. The provider creates the Droplet with cloud-init `user_data`. It disables
   password SSH login/root login and runs the same administrator preparation as
   `host install`: packages, account, subordinate IDs, linger and public key.
   It contains no controller private key, root password, backup secret or DO token.
3. PocketCargo waits for SSH as the ordinary owner. It persists the observed host
   fingerprint before transferring/executing assets. Initial trust is TOFU.
4. It uploads into a private temporary directory, verifies each checksum remotely,
   and runs `host init` as that owner. A working runtime skips reinstallation.
5. The explicit owner Docker socket loads/pulls the pinned tools image. The agent
   is installed through the existing container runtime. Host/group become running
   only after the agent acknowledges configuration.

System preparation occurs only at first boot; the controller keeps no root SSH
password/key and does not grant sudo or system Docker group membership to the
owner. It does not change the Droplet's SSH port. Default image remains Ubuntu
24.04 x64; no general distro/architecture support is implied.

## Retry and deletion

The manifest and owner key are saved before the provider request and remain stable
across retries. A partial create/readiness result saves the provider resource ID.
The stable host tag also reconciles a lost create response. Once ID/IP are present,
bootstrap retries reuse that resource instead of placing another order.

A failed setup can use **Retry setup** on the host detail page, or
`POST /api/vps/{id}/retry-attach`. Active setup tasks, deleted/deleting groups and
running hosts reject the retry. A provider's tools reference remains pinned by its
saved manifest. An incomplete/broken Docker installation may require explicit
repair through the provider console; retries do not overwrite it or grant elevated
access. Inspect cloud-init if the owner SSH account never becomes ready.

Deletion uses the provider hook and clears the saved resource ID after successful
(or already-completed) deletion. Missing IDs can be reconciled by the host tag.
The provider request and database are not one transaction: preserve error records
and audit managed host tags if both the create response and reconciliation fail.

An agent acknowledgement is configuration readiness. It does not certify callback
reachability, storage credentials or application health. Those need their own
acceptance checks.
