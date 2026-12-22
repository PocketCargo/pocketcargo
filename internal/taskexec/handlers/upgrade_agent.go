package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type agentUpgradeFunc func(context.Context, *domain.Host, config.BackupRuntimeConfig, agentexec.UpgradeHostAgentOptions) error

type UpgradeAgentHandler struct {
	services service.Services
	upgrade  agentUpgradeFunc
}

func NewUpgradeAgentHandler(services service.Services) Handler {
	return &UpgradeAgentHandler{services: services, upgrade: agentexec.UpgradeHostAgent}
}

func (h UpgradeAgentHandler) Type() domain.TaskType {
	return domain.TaskTypeUpgradeAgent
}

func (h UpgradeAgentHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil || task.HostID == "" || task.GroupID == "" {
		return errors.New("upgrade_agent requires host_id and group_id")
	}
	if h.services.Hosts == nil || h.services.Groups == nil {
		return errors.New("upgrade_agent requires host and group repositories")
	}
	host, err := h.services.Hosts.GetHost(ctx, task.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	group, err := h.services.Groups.GetGroup(ctx, task.GroupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if host.Status == domain.HostStatusDeleted || host.Status == domain.HostStatusDeleting ||
		group.Status == domain.GroupStatusDeleted || group.Status == domain.GroupStatusDeleting {
		return nil
	}
	if host.Status != domain.HostStatusRunning || group.Status != domain.GroupStatusRunning {
		return errors.New("VPS must be running before upgrading the backup agent")
	}
	if host.RuntimeProfile == nil || host.RuntimeProfile.ToolsImage == "" {
		return errors.New("only rootless hosts with a pinned tools image support agent upgrades")
	}
	if h.services.App == nil {
		return errors.New("application is not ready")
	}
	active, err := h.services.App.FindRecordsByFilter(
		"tasks",
		"(host={:host} || group={:group}) && id != {:id} && (status='pending' || status='running')",
		"",
		1,
		0,
		dbx.Params{"host": host.ID, "group": group.ID, "id": task.ID},
	)
	if err != nil {
		return err
	}
	if len(active) > 0 {
		return errors.New("wait for other host tasks to finish before upgrading the backup agent")
	}

	cfg := config.LoadBackupRuntime()
	if enabled, reason := agentexec.RuntimeEnabled(cfg); !enabled {
		return fmt.Errorf("%w: %s", agentexec.ErrAgentRuntimeDisabled, reason)
	}
	release := strings.TrimSpace(stringFromPayload(task.Payload, "release"))
	target := strings.TrimSpace(stringFromPayload(task.Payload, "target_tools_image"))
	if release == "" || target == "" {
		return errors.New("upgrade_agent task is missing its target release or tools image")
	}
	options := releaseassets.FromEnvironment(buildinfo.Version)
	options.Version = release
	manifest, err := options.Read(ctx)
	if err != nil {
		return fmt.Errorf("resolve upgrade release assets: %w", err)
	}
	if manifest.Release != release || manifest.ToolsImage != target {
		return errors.New("target release assets changed after the upgrade was queued; queue a new upgrade")
	}
	if host.RuntimeProfile.ToolsImage == target {
		// A prior attempt may have completed the switch before its task row was
		// saved or before the on-host upgrade marker was removed. Clear a stale
		// marker before checking health so it cannot block a later upgrade.
		if err := agentexec.ClearHostAgentUpgradeMarker(ctx, host); err != nil {
			return err
		}
		return agentexec.VerifyHostAgent(ctx, host)
	}
	archivePath := ""
	if manifest.ToolsArchive != nil {
		archivePath, err = options.Download(ctx, *manifest.ToolsArchive)
		if err != nil {
			return fmt.Errorf("download tools archive: %w", err)
		}
	}

	oldProfile := *host.RuntimeProfile
	upgrade := h.upgrade
	if upgrade == nil {
		upgrade = agentexec.UpgradeHostAgent
	}
	return upgrade(ctx, host, cfg, agentexec.UpgradeHostAgentOptions{
		TargetToolsImage: target,
		ToolsArchivePath: archivePath,
		Activate: func(profile *domain.HostRuntimeProfile) error {
			if profile == nil || profile.ToolsImage != target {
				return errors.New("upgrade activation profile does not match the target tools image")
			}
			var activated *domain.Host
			activate := func(scoped service.Services) error {
				fresh, err := scoped.Hosts.GetHost(ctx, host.ID)
				if err != nil {
					return err
				}
				freshGroup, err := scoped.Groups.GetGroup(ctx, group.ID)
				if err != nil {
					return err
				}
				if fresh.Status != domain.HostStatusRunning || freshGroup.Status != domain.GroupStatusRunning {
					return errors.New("VPS state changed during agent upgrade")
				}
				if fresh.RuntimeProfile == nil || *fresh.RuntimeProfile != oldProfile {
					return errors.New("host runtime changed during agent upgrade")
				}
				targetProfile := oldProfile
				targetProfile.ToolsImage = target
				fresh.RuntimeProfile = &targetProfile
				if err := scoped.Hosts.SaveHost(ctx, fresh); err != nil {
					return err
				}
				activated = fresh
				return nil
			}
			if err := h.services.App.RunInTransaction(func(tx pbcore.App) error {
				return activate(service.NewServices(pbstore.NewRepositories(tx), tx))
			}); err != nil {
				// PocketBase joins after-commit callback errors into the
				// transaction result, so confirm whether the pin actually
				// committed before treating the activation as failed.
				fresh, loadErr := h.services.Hosts.GetHost(ctx, host.ID)
				if loadErr != nil || fresh.RuntimeProfile == nil || fresh.RuntimeProfile.ToolsImage != target {
					return err
				}
				activated = fresh
			}
			// Update the caller only after the transaction has committed so
			// rollback always retains the previous profile on commit/hook errors.
			if activated != nil {
				*host = *activated
			}
			return nil
		},
	})
}
