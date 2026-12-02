package groupsapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

const (
	groupsCollectionPath = "/api/groups"
	groupsItemPrefix     = "/api/groups/"
)

type resolver func() (service.Services, error)

type saveGroupRequest struct {
	UserID       string `json:"user_id"`
	HostID       string `json:"host_id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
}

type groupResponse struct {
	ID           string `json:"id"`
	UserID       string `json:"user_id"`
	HostID       string `json:"host_id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

func Register(builder *appkit.Builder, resolve resolver) {
	builder.HandleRouteFunc("", groupsCollectionPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			handleCreateGroup(r.Context(), w, r, resolve, builder)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})

	builder.HandleRouteFunc("", groupsItemPrefix, func(w http.ResponseWriter, r *http.Request) {
		id, ok := common.PathID(r.URL.Path, groupsItemPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}

		switch r.Method {
		case http.MethodGet:
			handleGetGroup(r.Context(), w, r, resolve, id)
		case http.MethodPut, http.MethodPatch:
			handleUpdateGroup(r.Context(), w, r, resolve, id, builder)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})
}

func handleCreateGroup(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, caps appkit.CapabilityQuery) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	req := saveGroupRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.HostID == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "host_id is required"})
		return
	}

	host, err := services.Hosts.GetHost(ctx, req.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "host not found"})
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if host.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	group := &domain.Group{
		UserID:       userID,
		HostID:       req.HostID,
		Name:         req.Name,
		Status:       domain.GroupStatus(req.Status),
		ErrorMessage: req.ErrorMessage,
	}
	if group.Status == "" {
		group.Status = domain.GroupStatusProvisioning
	}

	if err := saveGroup(ctx, services, group, caps); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusCreated, mapGroup(group))
}

func handleGetGroup(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	group, err := services.Groups.GetGroup(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if group.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	common.WriteJSON(w, http.StatusOK, mapGroup(group))
}

func handleUpdateGroup(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string, caps appkit.CapabilityQuery) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	group, err := services.Groups.GetGroup(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if group.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	req := saveGroupRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if req.HostID != "" {
		host, err := services.Hosts.GetHost(ctx, req.HostID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "host not found"})
				return
			}
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if host.UserID != userID {
			common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		group.HostID = req.HostID
	}
	if req.Name != "" {
		group.Name = req.Name
	}
	if req.Status != "" {
		group.Status = domain.GroupStatus(req.Status)
	}
	group.ErrorMessage = req.ErrorMessage

	if err := saveGroup(ctx, services, group, caps); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, mapGroup(group))
}

func mapGroup(group *domain.Group) groupResponse {
	return groupResponse{
		ID:           group.ID,
		UserID:       group.UserID,
		HostID:       group.HostID,
		Name:         group.Name,
		Status:       string(group.Status),
		ErrorMessage: group.ErrorMessage,
		CreatedAt:    group.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    group.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// Serialize the single-host/group constraint with the write. Cloud can opt into
// shared_host; provider destruction still checks every group on the host.
func saveGroup(ctx context.Context, services service.Services, group *domain.Group, caps appkit.CapabilityQuery) error {
	if services.App == nil {
		return errors.New("application is not ready")
	}
	return services.App.RunInTransaction(func(tx pbcore.App) error {
		host, err := tx.FindRecordById("hosts", group.HostID)
		if err != nil {
			return err
		}
		if host.GetString("user") != group.UserID {
			return errors.New("host belongs to another owner")
		}
		if state := host.GetString("status"); state == "deleting" || state == "deleted" {
			return errors.New("host is being deleted")
		}
		if group.Status != domain.GroupStatusDeleted && !caps.IsCapabilityEnabled("shared_host") {
			others, err := tx.FindRecordsByFilter("groups", "host={:host} && id!={:id} && status!='deleted'", "", 1, 0, dbx.Params{"host": group.HostID, "id": group.ID})
			if err != nil {
				return err
			}
			if len(others) > 0 {
				return errors.New("this host already has a group")
			}
		}
		if group.ID != "" {
			old, err := tx.FindRecordById("groups", group.ID)
			if err != nil {
				return err
			}
			if old.GetString("host") != group.HostID {
				return errors.New("moving groups between hosts is not supported")
			}
		}
		return service.NewServices(pbstore.NewRepositories(tx), tx).Groups.SaveGroup(ctx, group)
	})
}
