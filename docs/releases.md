# Release assets and initialization

PocketCargo and `pocketcargo-agent` live in this repository and are released
together. The agent is a separate executable, not a separate product or repository.
The current release target is **Linux amd64**. macOS is a development environment;
native host management requires Linux. Other architectures are not released yet.

## Images and assets

| Output | Purpose |
| --- | --- |
| PC and agent `.tar.gz` archives | Native executables and license files |
| `pocketcargo-ui-<version>.zip` | Standalone static UI, editable API address and hosting instructions |
| `pocketcargo-linux-amd64` | Raw executable transferred during provider setup |
| `pocketcargo-agent-linux-amd64` | Raw agent executable for legacy host installation |
| `ghcr.io/pocketcargo/pocketcargo:<version>` | Control plane |
| `ghcr.io/pocketcargo/pocketcargo-tools:<version>` | Agent, Litestream, sqlite3 and filesystem tools |
| `pocketcargo-install-linux-amd64.json` | Version, archive URLs/SHA256 and immutable tools image digest |
| `checksums.txt` | Checksums for every release attachment |

Deploy the UI archive on your own static host; it is independent of the backend
binary and control-plane image. See [frontend deployment](frontend-deployment.md).

The tools image operates on application data for backup, restore and file tasks.
It is distinct from the application image selected from the settings catalog.
Changing application image versions does not change the host's tools pin.

`build/release-dependencies.json` fixes Docker/static rootless bundles and Litestream
with trusted-source URLs and SHA256 values. Preparation verifies downloaded bytes
before building image contexts. The images include PC's license; tools also include
Litestream's license and source/package notices. These notices do not replace the
full dependency and contributor rights review required before public distribution.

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
rejected. Agent/runtime upgrades need a separate explicit workflow; they are not
implemented by `init`. A broken saved runtime requires repair with its original
assets. Local image IDs require that exact image or its verified archive.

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

Validate the pipeline with a manual `Release` workflow run before pushing the
first version tag. After the tag is published, verify anonymous release-asset
download, anonymous `docker pull`, and `host init` on a fresh host.

GitHub does not expose an API for changing organization package visibility. After
the first image push, open the `pocketcargo` and `pocketcargo-tools` package
settings and change both to **Public**. The release workflow does not change
repository or package visibility.

Suggested first-release sequence:

1. Run `Release` with `workflow_dispatch`; inspect the preview artifact.
2. Push a canonical tag such as `v0.1.0`.
3. Confirm the release contains the PC/agent binaries, UI zip, installation
   manifest and checksums.
4. Make both GHCR packages public.
5. Verify anonymous asset download and `docker pull`.
6. Run `pocketcargo host init` on a fresh Linux host.

Local development checks (no publishing):

```sh
go test ./...
python3 -m unittest discover -s scripts/release -p 'test_*.py'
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
