package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type PurgeInstanceHandler struct {
	services service.Services
}

func NewPurgeInstanceHandler(services service.Services) Handler {
	return PurgeInstanceHandler{services: services}
}

func (h PurgeInstanceHandler) Type() domain.TaskType {
	return domain.TaskTypePurgeInstance
}

func (h PurgeInstanceHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.InstanceID == "" {
		return nil
	}
	if h.services.Instances == nil {
		return nil
	}

	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil {
		return nil
	}

	if instance.RetentionState != domain.RetentionStateDeleted || instance.Status != domain.InstanceStatusDeleted {
		return fmt.Errorf(
			"instance is not deleted: retention_state=%s status=%s",
			instance.RetentionState,
			instance.Status,
		)
	}

	if !boolFromPayload(task.Payload, "force") &&
		instance.BackupPurgeAfter != nil &&
		instance.BackupPurgeAfter.After(time.Now().UTC()) {
		return fmt.Errorf("instance purge is not due yet")
	}

	if host == nil {
		return errors.New("purge requires its saved host")
	}
	if !isDestroyedProviderHost(host) {
		if err := instanceexec.RemoveContainers(ctx, host, instance.ID, "", 0, true); err != nil {
			return err
		}
		if err := hostfs.RemoveInstance(ctx, host, instance.ID); err != nil {
			return err
		}
	}

	if h.services.Backups != nil {
		for {
			backups, err := h.services.Backups.ListBackupsByInstance(ctx, instance.ID, 5000)
			if err != nil {
				return err
			}
			if len(backups) == 0 {
				break
			}
			for _, backup := range backups {
				if backup == nil {
					continue
				}
				if err := cleanupBackup(ctx, host, backup); err != nil {
					return err
				}
				if err := h.services.Backups.DeleteBackup(ctx, backup.ID); err != nil {
					return err
				}
			}
		}
	}

	if h.services.App == nil {
		return errors.New("purge requires an application")
	}
	return h.services.App.RunInTransaction(func(tx pbcore.App) error {
		// All owned content is removed only after external cleanup succeeds. Task
		// history remains as an audit trail; it contains no runtime configuration.
		versions, err := tx.FindRecordsByFilter("instance_versions", "instance={:instance}", "", 0, 0, dbx.Params{"instance": instance.ID})
		if err != nil {
			return err
		}
		for _, version := range versions {
			for _, name := range []string{"version_artifacts", "version_envs"} {
				if err = deleteRowsByVersion(ctx, tx, name, version.Id); err != nil {
					return err
				}
			}
		}
		for _, name := range []string{"instance_versions", "db_generations", "storage_snapshots", "artifacts"} {
			rows, err := tx.FindRecordsByFilter(name, "instance={:instance}", "", 0, 0, dbx.Params{"instance": instance.ID})
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err = tx.DeleteWithContext(ctx, row); err != nil {
					return err
				}
			}
		}
		err = service.NewServices(pbstore.NewRepositories(tx), tx).Instances.DeleteInstance(ctx, instance.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
}

// Only a completed provider teardown confirms that the machine and its disk
// are gone. An unreachable attached host must still fail cleanup visibly.
func isDestroyedProviderHost(host *domain.Host) bool {
	return host != nil && host.Provider == "digitalocean" && host.Status == domain.HostStatusDeleted && host.ProviderHostID == ""
}
