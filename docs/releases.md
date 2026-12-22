# Release assets and initialization

PocketCargo and `pocketcargo-agent` live in this repository and are released
together. The agent is a separate executable, not a separate product or repository.
The current release target is **Linux amd64**. macOS is a development environment;
native host management requires Linux. Other architectures are not released yet.

## Images and assets

| Output | Purpose |
| --- | --- |
| PC and agent `.tar.gz` archives | Native executables, license files and third-party notices |
| `pocketcargo-ui-<version>.zip` | Static UI archive for same-origin serving by `pocketcargo install` or separate hosting |
| `install.sh` | Interactive systemd control-plane installer entry point (pins this release and verifies checksums) |
| `pocketcargo-linux-amd64` | Raw executable transferred during provider setup |
| `pocketcargo-agent-linux-amd64` | Raw agent executable for legacy host installation |
| `ghcr.io/pocketcargo/pocketcargo:<version>` | Control plane |
| `ghcr.io/pocketcargo/pocketcargo-tools:<version>` | Agent, Litestream, sqlite3 and filesystem tools |
| `pocketcargo-install-linux-amd64.json` | Version, archive URLs/SHA256 and immutable tools image digest |
| `THIRD_PARTY_NOTICES.md` | Full third-party notices and license texts for release artifacts |
| `checksums.txt` | Checksums for every release attachment |

The `install.sh` asset downloads the matching binary and UI archive, verifies
`checksums.txt`, and runs `pocketcargo install` interactively (systemd service,
same-origin UI, HTTPS choice, and daily local control-plane backups). The UI
archive can also be deployed on your own static host; it remains independent of
the backend binary and control-plane image. See [frontend deployment](frontend-deployment.md).

The tools image operates on application data for backup, restore and file tasks.
It is distinct from the application image selected from the settings catalog.
Changing application image versions does not change the host's tools pin.

`build/release-dependencies.json` fixes Docker/static rootless bundles and Litestream
with trusted-source URLs and SHA256 values. Preparation verifies downloaded bytes
before building image contexts. The control-plane image includes PC's license and
`THIRD_PARTY_NOTICES.md`; the tools image also includes Litestream's license, the
generated third-party notices and an `alpine-packages.txt` manifest of installed
Alpine packages (name, version, license and source origin) under
`/usr/share/licenses/pocketcargo-tools/`. The release archives, raw release directory
and standalone UI archive also carry `THIRD_PARTY_NOTICES.md`.

`THIRD_PARTY_NOTICES.md` is generated from the locked Go modules and frontend npm
package tree, plus the static Alpine/Litestream license texts in
`scripts/release/static-licenses/`. Regenerate or verify it with:

```sh
python3 scripts/release/generate_notices.py
python3 scripts/release/generate_notices.py --check
```

## Automatic installation

After the one-time administrator preparation, run as the ordinary runtime owner:

```sh
pocketcargo host init
```

A released binary selects its own exact version. The initializer downloads the
matching installation manifest over HTTPS, checks bounded/strict JSON, verifies
archive SHA256 values, installs Rootless Docker if needed, and pulls the tools
image by registry digest. It does not consult `latest`. Downloads are atomic,
rehash cached files before use, and reject symlink cache paths.

Options for controlled installs:

```sh
pocketcargo host init --release v1.2.3
pocketcargo host init --release-manifest /path/to/pocketcargo-install-linux-amd64.json \
  --release-manifest-sha256 VERIFIED_MANIFEST_SHA256 \
  --release-cache /path/to/private/cache
```

A local manifest is a trusted configuration input; its artifact URLs must still
use HTTPS. The optional manifest hash must come from an independently trusted
source. A manifest and its checksums alone do not establish authenticity.
Development builds require an explicit version or manifest. Do not combine release
selectors with manual `--docker-archive`, `--rootless-archive` or `--tools-image`.
`host init` bypasses server startup and does not load `.env`.

An existing installation reuses its saved tools pin without fetching a new release,
and does not restart a working Docker daemon. Selecting a different tools pin is
rejected. Agent/runtime upgrades use the separate explicit
`POST /api/vps/{id}/upgrade-agent` (or UI/CLI) workflow; they are never performed
by `init`. A broken saved runtime requires repair with its original assets. Local
image IDs require that exact image or its verified archive.

For DigitalOcean, the controller resolves the same assets before ordering a paid
resource. Its saved bootstrap snapshot retains hashes, local cache paths, recovery
URLs and the tools pin. Retries can refill a missing cache from the original URL
without selecting a newer version. Persisting the cache avoids repeated downloads.
See [provider setup](provider-rootless.md) for environment overrides and offline
local-file manifests.

## Private preview and publication

The `Release` workflow has two modes:

- **Manual dispatch:** snapshot binaries, verified dependencies, local image builds,
  smoke tests and a private Actions artifact retained for seven days. It makes no
  GitHub Release or registry writes. The preview includes a `docker save` archive,
  an image-ID installation manifest and `bootstrap-manifest.json` for controller
  provisioning from local files.
- **Push of a new `v*` tag:** test, build binaries/frontend, build and smoke-test
  both images, push versioned GHCR tags, capture the actual tools digest, validate
  the generated installation manifest, upload a draft Release, then publish it.
  An existing Release causes an early failure. No `latest` tags are produced.

A private preview's generated HTTPS URLs are placeholders for its intended release
location. Download and verify the artifact privately; use its local bootstrap
manifest for provisioning, or serve the preview files over trusted HTTPS and
regenerate its installation manifest with `bundle.py finalize --download-base`.
An Actions artifact is not itself an anonymous installation endpoint.

The installer makes anonymous requests and never forwards GitHub/registry tokens.
Private GitHub Release assets and private GHCR packages therefore cannot be used
by the default automatic installation path. Use local preview assets until the
release assets and packages are public. The workflow does not change repository
or package visibility; public anonymous downloads and pulls must be verified
before shipping.

## First public release

`v0.1.0` was published on 2026-12-02. The tag release workflow completed, the
PC/agent binaries, UI zip, installation manifest and checksums are public, and
both GHCR packages were made public. The following were verified:

- anonymous release-asset download and checksum verification;
- anonymous manifest lookup and digest-based image pull;
- `pocketcargo host init` on a fresh Ubuntu 24.04 amd64 host, including Rootless
  Docker and the manifest's tools image digest.

Release acceptance still does not cover a separate control plane attaching a
remote host over SSH, the real S3/B2 backup and restore matrix, the full
DigitalOcean provisioning/application/backup matrix on `v0.1.0`, browser and
static-UI deployment, whole-machine reboot recovery, or the complete
third-party/contributor rights review.

GitHub does not expose an API for changing organization package visibility. For
future releases, open the `pocketcargo` and `pocketcargo-tools` package settings
and set both to **Public** after the first image push. The release workflow does
not change repository or package visibility.

Local development checks (no publishing):

```sh
go test ./...
python3 -m unittest discover -s scripts/release -p 'test_*.py'
python3 scripts/release/generate_notices.py --check
goreleaser check
goreleaser release --snapshot --clean
(cd frontend && npm ci && npm run build)
python3 scripts/release/bundle.py prepare
```

Use GoReleaser v2.20.2 and Python 3.9+. Build the generated contexts with
`Dockerfile.runtime` / `Dockerfile`, then run `scripts/release/smoke.sh` against
those exact image tags and the canonical `v`-prefixed version. Use
`bundle.py finalize --tools-image <digest>` for a release manifest, or add
`--tools-archive <docker-save-file>` for a preview. `go run ./cmd/releasecheck
--manifest <file>` validates the result with the production parser.
