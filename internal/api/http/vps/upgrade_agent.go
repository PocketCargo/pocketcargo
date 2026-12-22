package vpsapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type upgradeAgentRequest struct {
	Release string `json:"release"`
}

type upgradeAgentResponse struct {
	OK               bool   `json:"ok"`
	VPSID            string `json:"vps_id"`
	GroupID          string `json:"group_id"`
	HostID           string `json:"host_id"`
	TaskID           string `json:"task_id"`
	Status           string `json:"status"`
	Release          string `json:"release"`
	TargetToolsImage string `json:"target_tools_image"`
}

type upgradeAgentConflict struct{ message string }

func (e upgradeAgentConflict) Error() string { return e.message }

func handleUpgradeAgent(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	services, err := resolve()
	if err != nil || services.App == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "application is not ready"})
		return
	}
	group, host, _, statusCode, err := loadOwnedVPS(ctx, services, userID, id)
	if err != nil {
		common.WriteJSON(w, statusCode, map[string]string{"error": err.Error()})
		return
	}
	if group.Status == domain.GroupStatusDeleted || group.Status == domain.GroupStatusDeleting || host.Status == domain.HostStatusDeleted || host.Status == domain.HostStatusDeleting {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "deleted VPS cannot upgrade its backup agent"})
		return
	}
	if group.Status != domain.GroupStatusRunning || host.Status != domain.HostStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "VPS must be running before upgrading its backup agent"})
		return
	}
	if host.RuntimeProfile == nil || host.RuntimeProfile.ToolsImage == "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host has no pinned rootless runtime tools image"})
		return
	}
	cfg := config.LoadBackupRuntime()
	if enabled, reason := agentexec.RuntimeEnabled(cfg); !enabled {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "backup-agent runtime is unavailable: " + reason})
		return
	}

	var req upgradeAgentRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := common.DecodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	options := releaseassets.FromEnvironment(buildinfo.Version)
	if release := strings.TrimSpace(req.Release); release != "" {
		canonical, err := releaseassets.CanonicalVersion(release)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		options.Version = canonical
	}
	manifest, err := options.Read(ctx)
	if err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	observedProfile := *host.RuntimeProfile
	if manifest.ToolsImage == observedProfile.ToolsImage {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "host already runs the target release tools image"})
		return
	}

	var task *domain.Task
	err = services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		freshGroup, err := scoped.Groups.GetGroup(ctx, group.ID)
		if err != nil {
			return err
		}
		freshHost, err := scoped.Hosts.GetHost(ctx, host.ID)
		if err != nil {
			return err
		}
		if freshGroup.Status != domain.GroupStatusRunning || freshHost.Status != domain.HostStatusRunning {
			return upgradeAgentConflict{"VPS must be running before upgrading its backup agent"}
		}
		if freshHost.RuntimeProfile == nil || *freshHost.RuntimeProfile != observedProfile {
			return upgradeAgentConflict{"host runtime changed; refresh before retrying"}
		}
		active, err := tx.FindRecordsByFilter(
			"tasks",
			"(host={:host} || group={:group}) && (status='pending' || status='running')",
			"",
			1,
			0,
			dbx.Params{"host": freshHost.ID, "group": freshGroup.ID},
		)
		if err != nil {
			return err
		}
		if len(active) > 0 {
			return upgradeAgentConflict{"wait for current host tasks to finish before upgrading the backup agent"}
		}
		task = &domain.Task{
			Type:       domain.TaskTypeUpgradeAgent,
			Status:     domain.TaskStatusPending,
			GroupID:    freshGroup.ID,
			HostID:     freshHost.ID,
			MaxRetries: 2,
			Payload: map[string]any{
				"reason":               "user_upgrade_agent",
				"host_id":              freshHost.ID,
				"group_id":             freshGroup.ID,
				"release":              manifest.Release,
				"target_tools_image":   manifest.ToolsImage,
				"previous_tools_image": observedProfile.ToolsImage,
			},
			IdempotencyKey: uniqueTaskKey("upgrade_agent", freshHost.ID),
		}
		return scoped.Tasks.SaveTask(ctx, task)
	})
	if err != nil {
		var conflict upgradeAgentConflict
		if errors.As(err, &conflict) {
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": conflict.Error()})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusAccepted, upgradeAgentResponse{
		OK:               true,
		VPSID:            group.ID,
		GroupID:          group.ID,
		HostID:           host.ID,
		TaskID:           task.ID,
		Status:           "upgrade_queued",
		Release:          manifest.Release,
		TargetToolsImage: manifest.ToolsImage,
	})
}
