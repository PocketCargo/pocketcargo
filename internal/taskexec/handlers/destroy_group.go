package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type DestroyGroupHandler struct {
	services service.Services
	hooks    appkit.HostPreDestroyHookSource
}

func NewDestroyGroupHandler(services service.Services, hooks appkit.HostPreDestroyHookSource) Handler {
	return DestroyGroupHandler{services: services, hooks: hooks}
}

func (h DestroyGroupHandler) Type() domain.TaskType {
	return domain.TaskTypeDestroyGroup
}

func (h DestroyGroupHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.GroupID == "" {
		return nil
	}
	if h.services.Groups == nil {
		return nil
	}

	group, err := h.services.Groups.GetGroup(ctx, task.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if group == nil {
		return nil
	}
	if group.Status == domain.GroupStatusDeleted && h.services.Hosts != nil {
		host, err := h.services.Hosts.GetHost(ctx, group.HostID)
		if err != nil {
			return err
		}
		if host != nil && host.Status == domain.HostStatusDeleted {
			return nil
		}
	}

	if h.services.Instances != nil {
		instances, err := h.services.Instances.ListInstancesByGroup(ctx, group.ID, 2000)
		if err != nil {
			return err
		}
		for _, instance := range instances {
			if instance == nil {
				continue
			}
			if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
				continue
			}
			return errors.New("group still has live instances")
		}
	}

	hostID := task.HostID
	if hostID == "" {
		hostID = group.HostID
	}

	if hostID != group.HostID {
		return errors.New("task host does not match group host")
	}

	if hostID != "" && h.services.Hosts != nil {
		host, err := h.services.Hosts.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		if host != nil {
			if h.services.App == nil {
				return errors.New("cannot verify host deletion scope")
			}
			err = h.services.App.RunInTransaction(func(tx pbcore.App) error {
				scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
				fresh, err := scoped.Hosts.GetHost(ctx, hostID)
				if err != nil {
					return err
				}
				others, err := tx.FindRecordsByFilter("groups", "host={:host} && id!={:group} && status!='deleted'", "", 1, 0, dbx.Params{"host": hostID, "group": group.ID})
				if err != nil {
					return err
				}
				if len(others) > 0 {
					return errors.New("host still has another active group")
				}
				var live struct{ Count int }
				if err = tx.DB().NewQuery(`SELECT COUNT(*) AS count FROM instances i JOIN groups g ON g.id=i.[group] WHERE g.host={:host} AND i.status!='deleted' AND i.retention_state!='deleted'`).Bind(dbx.Params{"host": hostID}).One(&live); err != nil {
					return err
				}
				if live.Count > 0 {
					return errors.New("host still has live instances")
				}
				fresh.Status = domain.HostStatusDeleting
				if err = scoped.Hosts.SaveHost(ctx, fresh); err != nil {
					return err
				}
				*host = *fresh
				return nil
			})
			if err != nil {
				return err
			}

			if host.Provider == "" && host.RuntimeProfile != nil {
				if err = agentexec.Uninstall(ctx, host); err != nil {
					return fmt.Errorf("detach rootless agent: %w", err)
				}
			}
		}
	}
	// Run pre-destroy hooks before any persistence change so a hook
	// failure leaves the group / host in `deleting` and the task can
	// be retried without leaving a phantom-deleted DB row pointing at
	// a still-billing droplet.
	if hostID != "" && h.hooks != nil {
		for i, hook := range h.hooks.HostPreDestroyHooks() {
			if hook == nil {
				continue
			}
			if err := hook(ctx, hostID); err != nil {
				return fmt.Errorf("destroy_group pre-destroy hook %d: %w", i, err)
			}
		}
	}

	if h.services.App == nil {
		return errors.New("cannot commit deletion without application")
	}
	return h.services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		freshGroup, err := scoped.Groups.GetGroup(ctx, group.ID)
		if err != nil {
			return err
		}
		freshGroup.Name = domain.DeletedResourceName(freshGroup.Name, freshGroup.ID, "vps")
		freshGroup.Status = domain.GroupStatusDeleted
		freshGroup.ErrorMessage = ""
		if err = scoped.Groups.SaveGroup(ctx, freshGroup); err != nil {
			return err
		}
		if hostID == "" {
			return nil
		}
		host, err := scoped.Hosts.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		host.Name = domain.DeletedResourceName(host.Name, host.ID, "host")
		host.Status = domain.HostStatusDeleted
		host.ErrorMessage = ""
		return scoped.Hosts.SaveHost(ctx, host)
	})
}
