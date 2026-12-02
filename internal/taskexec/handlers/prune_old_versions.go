package handlers

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

// PruneOldVersionsHandler removes archived instance_versions and superseded
// db_generations / storage_snapshots beyond a configurable retention window,
// along with their host-side directories and stopped Docker containers.
//
// Retention count comes from POCKETCARGO_VERSION_RETENTION_COUNT (default 3).
// "Retention window" means: for each resource type, keep the N most recent
// non-active rows by `created`. Older rows are pruned.
//
// Container cleanup discovers real names by instance/version ownership labels.
// Frozen recovery coordinates are not the running container coordinates. Legacy
// unlabeled versions use the validated version prefix; running containers remain.
//
// This handler is chained from publish_version (best-effort; failures don't
// break the publish itself). It is also safe to invoke standalone.
type PruneOldVersionsHandler struct {
	services service.Services
}

func NewPruneOldVersionsHandler(services service.Services) Handler {
	return PruneOldVersionsHandler{services: services}
}

func (h PruneOldVersionsHandler) Type() domain.TaskType {
	return domain.TaskTypePruneOldVersions
}

func (h PruneOldVersionsHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.InstanceID == "" {
		return nil
	}
	if h.services.Instances == nil || h.services.App == nil {
		return nil
	}

	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil {
		return nil
	}
	if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
		return nil
	}
	if host == nil {
		return nil
	}

	op, err := hostfs.ForHost(host)
	if err != nil {
		return err
	}

	keep := retentionCount()

	if err := h.pruneVersions(ctx, op, host, instance.ID, keep); err != nil {
		return err
	}
	if err := h.pruneGenerations(ctx, op, instance.ID, keep); err != nil {
		return err
	}
	if err := h.pruneSnapshots(ctx, op, instance.ID, keep); err != nil {
		return err
	}
	return nil
}

func retentionCount() int {
	raw := strings.TrimSpace(os.Getenv("POCKETCARGO_VERSION_RETENTION_COUNT"))
	if raw == "" {
		return 3
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 3
	}
	return n
}

func (h PruneOldVersionsHandler) pruneVersions(ctx context.Context, op hostfs.Operator, host *domain.Host, instanceID string, keep int) error {
	app := h.services.App
	rows := []*pbcore.Record{}
	query := app.RecordQuery("instance_versions").
		AndWhere(dbx.HashExp{"instance_versions.instance": instanceID}).
		AndWhere(dbx.HashExp{"instance_versions.status": "archived"}).
		OrderBy("instance_versions.version_no DESC").
		OrderBy("instance_versions.created DESC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	if len(rows) <= keep {
		return nil
	}
	for _, row := range rows[keep:] {
		if row == nil {
			continue
		}
		versionID := row.Id
		if err := instanceexec.RemoveContainers(ctx, host, instanceID, versionID, row.GetInt("version_no"), false); err != nil {
			return err
		}

		// Host directory
		dir := op.Layout().VersionDir(instanceID, versionID)
		if err := op.RunCommand(ctx, fmt.Sprintf("rm -rf -- %s", shellescape.Quote(dir))); err != nil {
			return err
		}

		// Cascade: remove version_artifacts links and version_envs rows for this version
		if err := deleteRowsByVersion(ctx, app, "version_artifacts", versionID); err != nil {
			return err
		}
		if err := deleteRowsByVersion(ctx, app, "version_envs", versionID); err != nil {
			return err
		}

		// Finally remove the instance_versions row itself
		if err := app.DeleteWithContext(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func (h PruneOldVersionsHandler) pruneGenerations(ctx context.Context, op hostfs.Operator, instanceID string, keep int) error {
	app := h.services.App
	// Keep all currently-referenced generations: a non-pruned archived version
	// row's paired_generation must remain. We don't want to delete a generation
	// that's still pointed at by a rollback target.
	referenced, err := referencedIDs(ctx, app, "instance_versions", "paired_generation", instanceID)
	if err != nil {
		return err
	}

	rows := []*pbcore.Record{}
	query := app.RecordQuery("db_generations").
		AndWhere(dbx.HashExp{"db_generations.instance": instanceID}).
		AndWhere(dbx.HashExp{"db_generations.status": "superseded"}).
		OrderBy("db_generations.generation_no DESC").
		OrderBy("db_generations.created DESC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	if len(rows) <= keep {
		return nil
	}
	for _, row := range rows[keep:] {
		if row == nil {
			continue
		}
		if _, stillReferenced := referenced[row.Id]; stillReferenced {
			continue
		}
		dir := op.Layout().GenerationDir(instanceID, row.Id)
		if err := op.RunCommand(ctx, fmt.Sprintf("rm -rf -- %s", shellescape.Quote(dir))); err != nil {
			return err
		}
		if err := app.DeleteWithContext(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func (h PruneOldVersionsHandler) pruneSnapshots(ctx context.Context, op hostfs.Operator, instanceID string, keep int) error {
	app := h.services.App
	referenced, err := referencedIDs(ctx, app, "instance_versions", "paired_storage_snapshot", instanceID)
	if err != nil {
		return err
	}

	rows := []*pbcore.Record{}
	query := app.RecordQuery("storage_snapshots").
		AndWhere(dbx.HashExp{"storage_snapshots.instance": instanceID}).
		AndWhere(dbx.HashExp{"storage_snapshots.status": "superseded"}).
		OrderBy("storage_snapshots.snapshot_no DESC").
		OrderBy("storage_snapshots.created DESC")
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	if len(rows) <= keep {
		return nil
	}
	for _, row := range rows[keep:] {
		if row == nil {
			continue
		}
		if _, stillReferenced := referenced[row.Id]; stillReferenced {
			continue
		}
		dir := op.Layout().SnapshotDir(instanceID, row.Id)
		if err := op.RunCommand(ctx, fmt.Sprintf("rm -rf -- %s", shellescape.Quote(dir))); err != nil {
			return err
		}
		if err := app.DeleteWithContext(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// deleteRowsByVersion drops every row in `collection` whose `version` field
// matches versionID. Used to cascade-delete version_artifacts links and
// version_envs rows when an instance_versions row is pruned.
func deleteRowsByVersion(ctx context.Context, app pbcore.App, collection, versionID string) error {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(collection).
		AndWhere(dbx.HashExp{collection + ".version": versionID})
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if err := app.DeleteWithContext(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// referencedIDs returns the set of non-empty values for `column` in
// `collection` rows belonging to `instanceID`. Used to keep
// db_generations / storage_snapshots that an archived version still
// references via paired_generation / paired_storage_snapshot.
func referencedIDs(ctx context.Context, app pbcore.App, collection, column, instanceID string) (map[string]struct{}, error) {
	rows := []*pbcore.Record{}
	query := app.RecordQuery(collection).
		AndWhere(dbx.HashExp{collection + ".instance": instanceID})
	if ctx != nil {
		query.WithContext(ctx)
	}
	if err := query.All(&rows); err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		if v := strings.TrimSpace(row.GetString(column)); v != "" {
			out[v] = struct{}{}
		}
	}
	return out, nil
}
