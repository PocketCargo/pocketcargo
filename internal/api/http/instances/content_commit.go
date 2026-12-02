package instancesapi

import (
	"context"
	"errors"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

// Release/data pointers and the task reservation become visible together.
func commitContentRelease(ctx context.Context, app pbcore.App, observed *domain.Instance, versionID string, rollback bool) (map[string]any, error) {
	var response map[string]any
	err := app.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		instance, err := services.Instances.GetInstance(ctx, observed.ID)
		if err != nil {
			return err
		}
		if instance.Status == domain.InstanceStatusMigrating || instance.RetentionState == domain.RetentionStateDeleted || instance.CurrentVersionID != observed.CurrentVersionID || instance.CurrentGeneration != observed.CurrentGeneration || instance.CurrentStorageSnapshot != observed.CurrentStorageSnapshot || instance.GroupID != observed.GroupID || instance.Status != observed.Status {
			return errors.New("instance changed; refresh before retrying")
		}
		busy, err := imageReleaseBusy(tx, instance.ID)
		if err != nil {
			return err
		}
		if busy {
			return errors.New("wait for the current instance task to finish")
		}
		version, err := tx.FindRecordById(instanceVersionsCollection, versionID)
		if err != nil {
			return err
		}
		expected := "draft"
		if rollback {
			expected = "archived"
		}
		if version.GetString("instance") != instance.ID || version.GetString("status") != expected || imageChanges(instance, version) || (rollback && version.GetBool("recovery_ready")) {
			return errors.New("release changed; refresh before retrying")
		}
		previous := instance.CurrentVersionID
		if active, err := findLatestVersionByStatus(ctx, tx, instance.ID, "active"); err != nil {
			return err
		} else if active != nil && active.Id != version.Id {
			active.Set("status", "archived")
			if err = tx.SaveWithContext(ctx, active); err != nil {
				return err
			}
			if previous == "" {
				previous = active.Id
			}
		}
		version.Set("status", "active")
		if err = tx.SaveWithContext(ctx, version); err != nil {
			return err
		}
		promotedGen, promotedSnap := "", ""
		if rollback {
			for collection, id := range map[string]string{dbGenerationsCollection: version.GetString("paired_generation"), storageSnapshotsCollection: version.GetString("paired_storage_snapshot")} {
				if id == "" {
					continue
				}
				row, err := tx.FindRecordById(collection, id)
				if err != nil {
					return err
				}
				if row.GetString("instance") != instance.ID {
					return errors.New("release data belongs to another instance")
				}
				if err = flipResourceToActive(ctx, tx, collection, instance.ID, id); err != nil {
					return err
				}
				if collection == dbGenerationsCollection {
					instance.CurrentGeneration = id
				} else {
					instance.CurrentStorageSnapshot = id
				}
			}
		} else {
			if row, err := promoteDraftDbGeneration(ctx, tx, instance.ID); err != nil {
				return err
			} else if row != nil {
				instance.CurrentGeneration = row.Id
				promotedGen = row.Id
			}
			if row, err := promoteDraftStorageSnapshot(ctx, tx, instance.ID); err != nil {
				return err
			} else if row != nil {
				instance.CurrentStorageSnapshot = row.Id
				promotedSnap = row.Id
			}
		}
		applyVersionImage(instance, version)
		instance.CurrentVersionID = version.Id
		instance.ReleasePrepared = false
		instance.LastErrorMessage = ""
		if err = services.Instances.SaveInstance(ctx, instance); err != nil {
			return err
		}
		group, err := services.Groups.GetGroup(ctx, instance.GroupID)
		if err != nil {
			return err
		}
		host, err := services.Hosts.GetHost(ctx, group.HostID)
		if err != nil {
			return err
		}
		reason, status, action := "publish_active_version", "published", "publish_queued"
		if rollback {
			reason, status, action = "rollback_to_version", "rolled_back", "rollback_queued"
		}
		task, err := queueInstanceActionTask(ctx, services, instance, group, host, domain.TaskTypePublishVersion, map[string]any{"reason": reason, "version_id": version.Id})
		if err != nil {
			return err
		}
		response = map[string]any{"ok": true, "instance_id": instance.ID, "version_id": version.Id, "version_no": version.GetInt("version_no"), "target_version_id": version.Id, "target_version_no": version.GetInt("version_no"), "previous_version_id": previous, "current_version_id": instance.CurrentVersionID, "current_generation": instance.CurrentGeneration, "current_storage_snapshot": instance.CurrentStorageSnapshot, "promoted_generation_id": promotedGen, "promoted_storage_snapshot": promotedSnap, "status": status, "runtime_action": action, "task_id": task.ID}
		return nil
	})
	return response, err
}
