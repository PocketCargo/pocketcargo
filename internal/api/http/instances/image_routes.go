package instancesapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/imagecatalog"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

func handleStageImage(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID string, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	_, _, _, _, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}
	var request struct {
		ImageID    *string `json:"image_id"`
		UseCurrent bool    `json:"use_current"`
	}
	if err := common.DecodeJSON(r, &request); err != nil || (request.ImageID == nil && !request.UseCurrent) || (request.ImageID != nil && request.UseCurrent) {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "provide image_id (empty selects the installation default) or use_current=true"})
		return
	}
	var image imagecatalog.Entry
	var err error
	if !request.UseCurrent {
		image, err = imagecatalog.ResolveSelection(app, userID, strings.TrimSpace(*request.ImageID))
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "selected image is unavailable"})
			return
		}
	}
	var draft *pbcore.Record
	err = app.RunInTransaction(func(tx pbcore.App) error {
		instance, err := tx.FindRecordById("instances", instanceID)
		if err != nil {
			return err
		}
		if instance.GetString("status") == "migrating" {
			return errors.New("wait for the current instance task to finish")
		}
		if request.UseCurrent {
			image = imagecatalog.Entry{Name: instance.GetString("image_name"), Version: instance.GetString("image_version"), Image: instance.GetString("image")}
			if image.Image == "" {
				image.Image = imagecatalog.DefaultImage()
			}
		}
		// Create a baseline for an instance that has never published content,
		// so its first image upgrade has a release to return to.
		active, err := findLatestVersionByStatus(ctx, tx, instanceID, "active")
		if err != nil {
			return err
		}
		if active == nil {
			col, err := tx.FindCollectionByNameOrId(instanceVersionsCollection)
			if err != nil {
				return err
			}
			no, err := nextVersionNo(ctx, tx, instanceID)
			if err != nil {
				return err
			}
			active = pbcore.NewRecord(col)
			active.Set("instance", instanceID)
			active.Set("version_no", no)
			active.Set("status", "active")
			active.Set("source", "initial_image")
			copyInstanceImageToVersion(instance, active)
			if err := tx.Save(active); err != nil {
				return err
			}
			instance.Set("current_version_id", active.Id)
			if err := tx.Save(instance); err != nil {
				return err
			}
			// An earlier env/file edit may already have created a draft.
			if existing, err := findLatestVersionByStatus(ctx, tx, instanceID, "draft"); err != nil {
				return err
			} else if existing != nil {
				existing.Set("version_no", no+1)
				if err := tx.Save(existing); err != nil {
					return err
				}
			}
		}
		draft, _, err = resolveOrCreateDraftVersion(ctx, tx, instanceID, "image_settings", true)
		if err != nil {
			return err
		}
		// An instance stays within its application family. The initial
		// installation default may select an explicitly named PocketBase build.
		currentName := instance.GetString("image_name")
		if currentName != "" && currentName != "PocketBase (default)" && image.Name != currentName {
			return errors.New("choose a version of the same application as this instance")
		}
		draft.Set("image", image.Image)
		draft.Set("image_name", image.Name)
		draft.Set("image_version", image.Version)
		draft.Set("image_digest", "")
		if request.UseCurrent {
			draft.Set("image_digest", instance.GetString("image_digest"))
		}
		return tx.Save(draft)
	})
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	view, err := buildVersionView(ctx, app, draft)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, view)
}

func copyInstanceImageToVersion(instance, version *pbcore.Record) {
	image := instance.GetString("image")
	if image == "" {
		image = imagecatalog.DefaultImage()
	}
	version.Set("image", image)
	for _, field := range []string{"image_name", "image_version", "image_digest"} {
		version.Set(field, instance.GetString(field))
	}
}

func imageChanges(instance *domain.Instance, version *pbcore.Record) bool {
	image := instance.Image
	if image == "" {
		image = imagecatalog.DefaultImage()
	}
	return version.GetString("image") != "" && (version.GetString("image") != image || version.GetString("image_name") != instance.ImageName || version.GetString("image_version") != instance.ImageVersion || (version.GetString("image_digest") != "" && version.GetString("image_digest") != instance.ImageDigest))
}

func applyVersionImage(instance *domain.Instance, version *pbcore.Record) {
	if version.GetString("image") == "" {
		return
	}
	instance.Image = version.GetString("image")
	instance.ImageName = version.GetString("image_name")
	instance.ImageVersion = version.GetString("image_version")
	instance.ImageDigest = version.GetString("image_digest")
}

func imageReleaseBusy(app pbcore.App, instanceID string) (bool, error) {
	return service.InstanceOperationBusy(app, instanceID)
}

func handleRetryRelease(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, instanceID, versionID string, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	_, instance, group, host, app, ok := loadContentContext(ctx, w, resolve, userID, instanceID, opts)
	if !ok {
		return
	}
	if instance.CurrentVersionID != versionID || (instance.Status != domain.InstanceStatusStopped && instance.Status != domain.InstanceStatusError) {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "only the current release of a stopped instance can be redeployed"})
		return
	}
	var task *domain.Task
	err := app.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := services.Instances.GetInstance(ctx, instanceID)
		if err != nil {
			return err
		}
		if fresh.CurrentVersionID != versionID || fresh.Status != instance.Status || fresh.GroupID != instance.GroupID {
			return errors.New("instance changed; refresh before retrying")
		}
		fresh.ReleasePrepared = false
		task, err = queueInstanceActionTask(ctx, services, fresh, group, host, domain.TaskTypePublishVersion, map[string]any{"version_id": versionID, "reason": "retry_release_preparation"})
		return err
	})
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": task.ID})
}

// Queue preparation without changing release/data pointers. The worker pulls,
// checkpoints and commits those pointers atomically after preparation succeeds.
func queueImageRelease(ctx context.Context, w http.ResponseWriter, app pbcore.App, instance *domain.Instance, group *domain.Group, host *domain.Host, target *pbcore.Record, rollback bool) {
	if instance.Status != domain.InstanceStatusStopped && instance.Status != domain.InstanceStatusError {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "stop the instance before changing its image or restoring a release"})
		return
	}
	if rollback && (!target.GetBool("recovery_ready") || target.GetString("image_digest") == "") {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "this release has no pinned image and pre-upgrade recovery point"})
		return
	}
	var task *domain.Task
	err := app.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := services.Instances.GetInstance(ctx, instance.ID)
		if err != nil {
			return err
		}
		busy, err := imageReleaseBusy(tx, instance.ID)
		if err != nil {
			return err
		}
		if busy {
			return errors.New("wait for the current release task to finish")
		}
		if fresh.Status != instance.Status || fresh.CurrentVersionID != instance.CurrentVersionID || fresh.GroupID != instance.GroupID {
			return errors.New("instance changed; refresh before retrying")
		}
		version, err := tx.FindRecordById(instanceVersionsCollection, target.Id)
		if err != nil {
			return err
		}
		expected := "draft"
		if rollback {
			expected = "archived"
		}
		if version.GetString("status") != expected {
			return errors.New("release state changed; refresh before retrying")
		}
		if !rollback {
			for _, collection := range []string{dbGenerationsCollection, storageSnapshotsCollection} {
				rows, err := tx.FindRecordsByFilter(collection, "instance={:instance} && status='draft'", "", 1, 0, dbx.Params{"instance": instance.ID})
				if err != nil {
					return err
				}
				if len(rows) > 0 {
					return errors.New("publish uploaded database/storage drafts with the current image before upgrading the image")
				}
			}
		}
		task, err = queueInstanceActionTask(ctx, services, fresh, group, host, domain.TaskTypePublishVersion, map[string]any{"version_id": target.Id, "managed_image_release": true, "rollback": rollback, "previous_version_id": fresh.CurrentVersionID})
		return err
	})
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "instance_id": instance.ID, "version_id": target.Id, "version_no": target.GetInt("version_no"), "status": "queued", "runtime_action": "image_release_queued", "task_id": task.ID})
}
