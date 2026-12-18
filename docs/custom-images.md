# Custom PocketBase images

Use **Settings → Custom images** to add applications and their deployable versions. Each entry contains an application name, an application version, and an image reference such as `ghcr.io/your-org/my-app:1.0.0`. Reuse the application name to group versions. The application version is a label; it does not have to match the embedded PocketBase framework version.

When creating an instance, choose the application and version. PocketCargo copies the name, version, and image reference onto the instance. Editing or deleting a catalog entry does not change those saved values. Existing instances select upgrades through a release draft, rather than by directly editing the instance's image fields. Releases snapshot the image together with JS hooks, migrations, and environment variables.

The built-in **PocketBase (default)** choice uses `POCKETCARGO_INSTANCE_IMAGE` (or the `runtime.instance_image` setting), falling back to `ghcr.io/pocketcargo/pocketbase:v0.40.6`. New instances save that reference too. Instances created before the custom-image migration use the runtime's global default until an image is recorded by a release.

The **Settings → Images** page can query a public OCI/Docker registry for available semantic-version tags (`GET /api/settings/images/discover?repository=...`, for example `ghcr.io/pocketcargo/pocketbase`). Discovered versions can be added individually or all at once to the catalog. Per-architecture tags (such as `-amd64` or `-arm64`) are ignored. Discovery and catalog updates never change existing instances or releases: an instance keeps its saved image until an explicit Draft image → Publish Draft flow is completed.

## Runtime contract

Custom images must run a PocketBase application compatible with the existing runtime:

| Setting | Required behavior |
| --- | --- |
| HTTP | Listen on `0.0.0.0:8090` |
| Database | Use `/pb_data/data.db` |
| Local file storage | Use `/pb_data/storage` |
| External JS hooks | Use `/pb_hooks` when the application supports JS hooks |
| External migrations | Accept `--migrationsDir=/pb_migrations` appended to the image entrypoint |
| Permissions | The application must be able to write to the host-mounted data directories |
| Architecture | Publish a Linux image compatible with the managed host's CPU architecture |

Configure the executable, `serve` subcommand, HTTP address, and data directory in the image's entrypoint. For a binary that registers the migration command flags, an entrypoint can look like:

```dockerfile
ENTRYPOINT ["/app/myapp", "serve", "--http=0.0.0.0:8090", "--dir=/pb_data"]
```

PocketCargo appends `--migrationsDir=/pb_migrations`. If your application uses external JS hooks, its startup configuration must also enable them and point at `/pb_hooks`. Building with the PocketBase framework alone does not guarantee compatibility; check which command flags and plugins your application registers.

PocketCargo mounts `/pb_data`, `/pb_data/storage`, `/pb_hooks`, and `/pb_migrations` over paths inside the image. Files baked into those image directories are hidden by the mounts. Compile Go extensions into the application binary and manage external hooks/migrations through PocketCargo content versions. Extra databases, files stored outside these directories, and external storage are not automatically covered by the existing backup workflow.

## Image references and deployment

- Include an explicit tag or a `sha256` digest. References without a tag/digest are rejected.
- Catalog entries accept tags or `repository@sha256:<64 hex characters>`. Release preparation records a registry digest and the runtime uses that digest. Catalog editing alone does not resolve a digest. Instances that have never published a release retain the earlier start behavior.
- Saving an entry validates its format. It does not pull the image or check runtime compatibility.
- Use publicly pullable images. This settings page does not manage registry credentials.
- Instances continue using the existing Docker start/restart behavior. A successful Docker start is not an application readiness check.
- Catalog labels do not establish database compatibility. Restoring data or downgrading an application needs a compatible application and database schema.

## Upgrading and restoring a release

1. Add the new version to **Settings → Custom images** using the same application name.
2. In the instance's **Draft image** section, choose the version and select **Save to Draft**. This snapshots the catalog entry; subsequent catalog edits do not change the draft. **Keep current image** works even if the catalog entry has been deleted.
3. Stop the instance, then select **Publish Draft**. Image changes require a stopped instance. First publish pending database/storage uploads with the current image before upgrading the image; mixing a replacement database with an image upgrade is not supported.
4. The background task verifies the containers are stopped, pulls and pins the target image, and creates a host-local recovery copy of the current database and local attachments. It prepares a separate writable data copy for the new release. SQLite's backup API copies `data.db` and `auxiliary.db` consistently; `sqlite3` is installed by the host bootstrap.
5. Once preparation completes, refresh and start the instance. Preparation completion is not an application readiness check. If preparation fails before commit, the old release and data pointers remain; after commit, an incomplete deployment blocks start/restart and offers **Retry Release Preparation**.

The instance remains within its application family; the installation default can move to a named application. Use distinct catalog version labels for image updates, including when using a mutable image tag. Ordinary JS/env publications inherit the release's pinned digest and retain the existing running-instance publish flow.

**Release history → Restore Release** restores the old image, hooks, migrations, env, database and local attachments together. It requires a stopped instance and an archived release with a pinned image and complete checkpoint. Restore copies the checkpoint into new working directories; it does not run the application directly on the frozen checkpoint. The release being left also receives a checkpoint, so it can be restored later while retained. The first image upgrade creates an initial baseline release if needed.

A checkpoint represents the data captured when that release was last left during an image switch. Writes made after that checkpoint will not appear in the restored application. Legacy releases without such checkpoints are shown without a restore action in the UI. Existing content rollback API behavior remains available for legacy releases using the same image.

Checkpoints are directories on the **same managed host**, stored as `source=release` DB generation/storage snapshot records. They follow `POCKETCARGO_VERSION_RETENTION_COUNT` and are not off-host disaster recovery backups. Maintain normal backups and enough disk space for both the checkpoint and new working copy. Registry access is still needed if a pinned image is no longer cached on the host.

## API

All endpoints require PocketCargo user authentication. Catalog entries are scoped to the authenticated owner; direct PocketBase collection API access is locked.

| Method | Endpoint | Purpose |
| --- | --- | --- |
| GET | `/api/settings/images` | List entries and the current default image reference |
| POST | `/api/settings/images` | Add `{ "name", "version", "image" }` |
| PUT | `/api/settings/images/:id` | Replace an entry's name, version, and reference |
| DELETE | `/api/settings/images/:id` | Remove an entry from future deployment choices |
| PUT | `/api/instances/:id/versions/draft/image` | Stage `{ "image_id": "..." }` or `{ "use_current": true }` |
| GET | `/api/settings/images/discover?repository=...` | List semantic-version tags available in a public registry repository |
| POST | `/api/instances/:id/versions/:versionId/publish` | Publish the draft; image changes queue preparation without immediately changing the active release |
| POST | `/api/instances/:id/versions/:versionId/rollback` | Restore a retained image/data checkpoint |
| POST | `/api/instances/:id/versions/:versionId/deploy` | Retry preparation of the current release on a stopped/error instance |

`POST /api/instances` accepts optional `image_id`. An omitted or empty value selects the installation default. The instance response includes the saved `image`, `image_name`, `image_version`, `image_digest`, and `release_prepared`; these are read-only through the instance update API.

## Rootless integration status

The prepared-host Rootless execution path includes a container agent and
backup/restore adapters. Administrator preparation, ordinary-user initialization,
host attachment and the UI path are implemented for supported Linux hosts. The
current image USER contract supports default namespace UID 0 or explicit numeric
`uid:gid`; named users and nonzero UIDs without a group are rejected. See
[Rootless runtime](./rootless-runtime.md).
