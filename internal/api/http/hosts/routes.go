package hostsapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

const (
	hostsCollectionPath = "/api/hosts"
	hostsItemPrefix     = "/api/hosts/"
)

type resolver func() (service.Services, error)

type saveHostRequest struct {
	UserID       string `json:"user_id"`
	Name         string `json:"name"`
	AccessMode   string `json:"access_mode"`
	IP           string `json:"ip"`
	SSHUser      string `json:"ssh_user"`
	SSHPort      int    `json:"ssh_port"`
	SSHKey       string `json:"ssh_key"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
}

type hostResponse struct {
	ID             string `json:"id"`
	UserID         string `json:"user_id"`
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	ProviderHostID string `json:"provider_host_id"`
	Region         string `json:"region"`
	ProviderSize   string `json:"provider_size"`
	AccessMode     string `json:"access_mode"`
	IP             string `json:"ip"`
	SSHUser        string `json:"ssh_user"`
	SSHPort        int    `json:"ssh_port"`
	Status         string `json:"status"`
	ErrorMessage   string `json:"error_message"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

func Register(builder *appkit.Builder, resolve resolver) {
	builder.HandleRouteFunc("", hostsCollectionPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			handleCreateHost(r.Context(), w, r, resolve)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})

	builder.HandleRouteFunc("", hostsItemPrefix, func(w http.ResponseWriter, r *http.Request) {
		id, ok := common.PathID(r.URL.Path, hostsItemPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}

		switch r.Method {
		case http.MethodGet:
			handleGetHost(r.Context(), w, r, resolve, id)
		case http.MethodPut, http.MethodPatch:
			handleUpdateHost(r.Context(), w, r, resolve, id)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})
}

func handleCreateHost(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	req := saveHostRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	host := &domain.Host{
		UserID:       userID,
		Name:         req.Name,
		AccessMode:   domain.AccessMode(req.AccessMode),
		IP:           req.IP,
		SSHUser:      req.SSHUser,
		SSHPort:      req.SSHPort,
		SSHKey:       req.SSHKey,
		Status:       domain.HostStatus(req.Status),
		ErrorMessage: req.ErrorMessage,
	}

	if host.AccessMode == "" {
		host.AccessMode = domain.AccessModeSSH
	}
	if host.Status == "" {
		host.Status = domain.HostStatusCreating
	}

	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusCreated, mapHost(host))
}

func handleGetHost(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	host, err := services.Hosts.GetHost(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if host.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	common.WriteJSON(w, http.StatusOK, mapHost(host))
}

func handleUpdateHost(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	host, err := services.Hosts.GetHost(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if host.UserID != userID {
		common.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	req := saveHostRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if req.Name != "" {
		host.Name = req.Name
	}
	if req.AccessMode != "" {
		host.AccessMode = domain.AccessMode(req.AccessMode)
	}
	if req.IP != "" {
		host.IP = req.IP
	}
	if req.SSHUser != "" {
		host.SSHUser = req.SSHUser
	}
	if req.SSHPort != 0 {
		host.SSHPort = req.SSHPort
	}
	if req.SSHKey != "" {
		host.SSHKey = req.SSHKey
	}
	if req.Status != "" {
		host.Status = domain.HostStatus(req.Status)
	}
	host.ErrorMessage = req.ErrorMessage

	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, mapHost(host))
}

func mapHost(host *domain.Host) hostResponse {
	return hostResponse{
		ID:             host.ID,
		UserID:         host.UserID,
		Name:           host.Name,
		Provider:       host.Provider,
		ProviderHostID: host.ProviderHostID,
		Region:         host.Region,
		ProviderSize:   host.ProviderSize,
		AccessMode:     string(host.AccessMode),
		IP:             host.IP,
		SSHUser:        host.SSHUser,
		SSHPort:        host.SSHPort,
		Status:         string(host.Status),
		ErrorMessage:   host.ErrorMessage,
		CreatedAt:      host.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:      host.UpdatedAt.UTC().Format(time.RFC3339),
	}
}
