package vpsapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
)

func handleSyncAgent(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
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
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "deleted VPS cannot sync its backup agent"})
		return
	}
	if group.Status != domain.GroupStatusRunning || host.Status != domain.HostStatusRunning {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "VPS must be running before syncing its backup agent"})
		return
	}
	active, err := services.App.FindRecordsByFilter(
		"tasks",
		"host={:host} && type='upgrade_agent' && (status='pending' || status='running')",
		"",
		1,
		0,
		dbx.Params{"host": host.ID},
	)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if len(active) > 0 {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "wait for the active backup-agent upgrade task to finish"})
		return
	}

	syncCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := agentexec.SyncHostConfig(syncCtx, host, config.LoadBackupRuntime()); err != nil {
		switch {
		case errors.Is(err, agentexec.ErrAgentRuntimeDisabled), errors.Is(err, agentexec.ErrAgentHostUnmanageable):
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		case errors.Is(err, context.DeadlineExceeded):
			common.WriteJSON(w, http.StatusGatewayTimeout, map[string]string{"error": "timed out syncing backup agent: " + err.Error()})
		default:
			common.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to sync backup agent: " + err.Error()})
		}
		return
	}

	common.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"vps_id":   group.ID,
		"group_id": group.ID,
		"host_id":  host.ID,
		"status":   "synced",
	})
}
