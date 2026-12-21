package vpsapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"golang.org/x/crypto/ssh"
)

const (
	vpsCollectionPath = "/api/vps"
	vpsItemPrefix     = "/api/vps/"
	vpsSubCredentials = "credentials"
)

type resolver func() (service.Services, error)

type RegisterOptions struct {
	LocalHostEnabled bool
}

type createVPSRequest struct {
	Name         string `json:"name"`
	AccessMode   string `json:"access_mode"`
	IP           string `json:"ip"`
	SSHUser      string `json:"ssh_user"`
	SSHPort      int    `json:"ssh_port"`
	SSHKey       string `json:"ssh_key"`
	Password     string `json:"password"`
	ConfigureSSH bool   `json:"configure_ssh"`
	Provider     string `json:"provider"`
	Region       string `json:"region"`
	ProviderSize string `json:"provider_size"`
}

type deleteVPSRequest struct {
	VPSID string `json:"vps_id"`
}

type vpsResponse struct {
	SetupMode      string `json:"setup_mode"`
	RuntimeKind    string `json:"runtime_kind"`
	RuntimeOwner   string `json:"runtime_owner,omitempty"`
	VPSID          string `json:"vps_id"`
	GroupID        string `json:"group_id"`
	HostID         string `json:"host_id"`
	Name           string `json:"name"`
	AccessMode     string `json:"access_mode"`
	HostStatus     string `json:"host_status"`
	GroupStatus    string `json:"group_status"`
	IP             string `json:"ip"`
	Provider       string `json:"provider"`
	ProviderHostID string `json:"provider_host_id"`
	Region         string `json:"region"`
	ProviderSize   string `json:"provider_size"`
	ErrorMessage   string `json:"error_message"`
	InstanceCount  int    `json:"instance_count"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type createVPSResponse struct {
	OK          bool   `json:"ok"`
	VPSID       string `json:"vps_id"`
	GroupID     string `json:"group_id"`
	HostID      string `json:"host_id"`
	Status      string `json:"status"`
	TaskID      string `json:"task_id"`
	AccessMode  string `json:"access_mode"`
	Provisioner string `json:"provisioner"`
}

type vpsCredentialsResponse struct {
	OK                bool   `json:"ok"`
	VPSID             string `json:"vps_id"`
	GroupID           string `json:"group_id"`
	HostID            string `json:"host_id"`
	AccessMode        string `json:"access_mode"`
	IP                string `json:"ip"`
	SSHUser           string `json:"ssh_user"`
	SSHPort           int    `json:"ssh_port"`
	SSHPrivateKey     string `json:"ssh_private_key"`
	SSHPublicKey      string `json:"ssh_public_key"`
	SSHPassword       string `json:"ssh_password"`
	SSHPasswordExists bool   `json:"ssh_password_exists"`
}

type deleteVPSResponse struct {
	OK                         bool   `json:"ok"`
	VPSID                      string `json:"vps_id"`
	Status                     string `json:"status"`
	State                      string `json:"state"`
	TaskID                     string `json:"task_id"`
	QueuedStopInstanceCount    int    `json:"queued_stop_instance_count"`
	QueuedDestroyInstanceCount int    `json:"queued_destroy_instance_count"`
	WaitingInstanceTasks       int    `json:"waiting_instance_tasks"`
	LiveInstanceCount          int    `json:"live_instance_count"`
}

type listVPSResponse struct {
	Items []vpsResponse `json:"items"`
}

func Register(builder *appkit.Builder, resolve resolver, opts RegisterOptions) {
	builder.HandleRouteFunc("", "/api/vps/attach/doctor", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handleAttachDoctor(r.Context(), w, r, opts)
	})
	builder.HandleRouteFunc("", "/api/vps/attach", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handleAttachVPS(r.Context(), w, r, resolve, opts)
	})
	builder.HandleRouteFunc("", "/api/vps/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handleBootstrapVPS(r.Context(), w, r, resolve, opts)
	})

	builder.HandleRouteFunc("", vpsCollectionPath, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleListVPS(r.Context(), w, r, resolve)
		case http.MethodPost:
			handleCreateVPS(r.Context(), w, r, resolve, opts)
		case http.MethodDelete:
			req := deleteVPSRequest{}
			if err := common.DecodeJSON(r, &req); err != nil {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if req.VPSID == "" {
				common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "vps_id is required"})
				return
			}
			handleDeleteVPS(r.Context(), w, r, resolve, req.VPSID)
		default:
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		}
	})

	builder.HandleRouteFunc("", vpsItemPrefix, func(w http.ResponseWriter, r *http.Request) {
		id, subresource, ok := parseVPSPath(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}

		if subresource == "" {
			switch r.Method {
			case http.MethodGet:
				handleGetVPS(r.Context(), w, r, resolve, id)
			case http.MethodDelete:
				handleDeleteVPS(r.Context(), w, r, resolve, id)
			default:
				http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			}
			return
		}

		switch subresource {
		case "retry-attach":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			handleRetryAttachment(r.Context(), w, r, resolve, id)
		case "sync-agent":
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			handleSyncAgent(r.Context(), w, r, resolve, id)
		case vpsSubCredentials:
			switch r.Method {
			case http.MethodGet:
				handleGetVPSCredentials(r.Context(), w, r, resolve, id)
			default:
				http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			}
		default:
			http.NotFound(w, r)
		}
	})
}

func handleListVPS(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	includeDeleted := parseBoolQuery(r.URL.Query().Get("include_deleted"))
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		if parsed > 200 {
			parsed = 200
		}
		limit = parsed
	}

	groups, err := services.Groups.ListGroupsByUser(ctx, userID, limit)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	hosts, err := services.Hosts.ListHostsByUser(ctx, userID, 500)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	hostByID := make(map[string]*domain.Host, len(hosts))
	for _, host := range hosts {
		if host == nil || host.ID == "" {
			continue
		}
		hostByID[host.ID] = host
	}

	items := make([]vpsResponse, 0, len(groups))
	for _, group := range groups {
		if group == nil || group.ID == "" {
			continue
		}

		host, ok := hostByID[group.HostID]
		if !ok || host == nil {
			continue
		}
		if !includeDeleted && (group.Status == domain.GroupStatusDeleted || host.Status == domain.HostStatusDeleted) {
			continue
		}

		instances, listErr := services.Instances.ListInstancesByGroup(ctx, group.ID, 1000)
		if listErr != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": listErr.Error()})
			return
		}

		activeCount := 0
		for _, instance := range instances {
			if instance == nil {
				continue
			}
			if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
				continue
			}
			activeCount++
		}

		items = append(items, mapVPS(group, host, activeCount))
	}

	common.WriteJSON(w, http.StatusOK, listVPSResponse{Items: items})
}

func handleCreateVPS(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	req := createVPSRequest{}
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	accessMode := normalizeAccessMode(req.AccessMode)
	if accessMode == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "access_mode must be local or ssh"})
		return
	}

	if accessMode == domain.AccessModeLocal && !opts.LocalHostEnabled {
		common.WriteJSON(w, http.StatusConflict, map[string]string{
			"error": "local access_mode is available only on native Linux; use ssh access_mode instead",
			"code":  "LOCAL_MODE_REQUIRES_SSH",
			"hint":  "set access_mode=ssh and provide ip with ssh credentials",
		})
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}

	provider := strings.TrimSpace(req.Provider)
	if provider != "" && provider != "digitalocean" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "only digitalocean provider is supported"})
		return
	}
	if provider != "" && accessMode != domain.AccessModeSSH {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "provider hosts require ssh access_mode"})
		return
	}

	sshUser := strings.TrimSpace(req.SSHUser)
	sshPort := req.SSHPort
	sshKey := strings.TrimSpace(req.SSHKey)
	password := strings.TrimSpace(req.Password)
	ip := strings.TrimSpace(req.IP)

	if accessMode == domain.AccessModeSSH && provider == "" {
		if ip == "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "ip is required for ssh access_mode"})
			return
		}
		if sshUser == "" {
			sshUser = "root"
		}
		if sshPort == 0 {
			sshPort = 22
		}
		if sshKey == "" && password == "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "provide ssh_key or password"})
			return
		}
		if sshKey != "" && password != "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "ssh_key and password cannot be used together"})
			return
		}
	}
	if provider != "" {
		if ip != "" || sshKey != "" || password != "" {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "provider hosts cannot specify ip or ssh credentials"})
			return
		}
		req.Name = name
		req.Provider = provider
		req.Region = strings.TrimSpace(req.Region)
		req.ProviderSize = strings.TrimSpace(req.ProviderSize)
		createRootlessProviderHost(ctx, w, services, userID, req)
		return
	}

	if accessMode == domain.AccessModeLocal {
		ip = ""
		sshUser = ""
		sshPort = 0
		sshKey = ""
		password = ""
	}

	host := &domain.Host{
		UserID:       userID,
		SetupMode:    domain.HostSetupLegacy,
		Name:         name,
		Provider:     provider,
		Region:       strings.TrimSpace(req.Region),
		ProviderSize: strings.TrimSpace(req.ProviderSize),
		AccessMode:   accessMode,
		IP:           ip,
		SSHUser:      sshUser,
		SSHPort:      sshPort,
		SSHKey:       sshKey,
		ConfigureSSH: req.ConfigureSSH,
		Status:       domain.HostStatusProvisioning,
		ErrorMessage: "",
	}
	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	group := &domain.Group{
		UserID:       userID,
		HostID:       host.ID,
		Name:         name,
		Status:       domain.GroupStatusProvisioning,
		ErrorMessage: "",
	}
	if err := services.Groups.SaveGroup(ctx, group); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	task := &domain.Task{
		Type:       domain.TaskTypeProvisionHost,
		Status:     domain.TaskStatusPending,
		GroupID:    group.ID,
		HostID:     host.ID,
		MaxRetries: 3,
		Payload: map[string]any{
			"host_id":       host.ID,
			"group_id":      group.ID,
			"access_mode":   string(accessMode),
			"ip":            ip,
			"ssh_user":      sshUser,
			"ssh_port":      sshPort,
			"ssh_key":       sshKey,
			"password":      password,
			"configure_ssh": req.ConfigureSSH,
		},
		IdempotencyKey: uniqueTaskKey("provision_host", group.ID),
	}

	if err := services.Tasks.SaveTask(ctx, task); err != nil {
		failure := "failed to enqueue provision_host task: " + err.Error()
		host.Status = domain.HostStatusError
		host.ErrorMessage = failure
		_ = services.Hosts.SaveHost(ctx, host)
		group.Status = domain.GroupStatusError
		group.ErrorMessage = failure
		_ = services.Groups.SaveGroup(ctx, group)
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": failure})
		return
	}

	common.WriteJSON(w, http.StatusCreated, createVPSResponse{
		OK:          true,
		VPSID:       group.ID,
		GroupID:     group.ID,
		HostID:      host.ID,
		Status:      string(group.Status),
		TaskID:      task.ID,
		AccessMode:  string(accessMode),
		Provisioner: "provision_host",
	})
}

func handleGetVPS(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	group, host, count, statusCode, err := loadOwnedVPS(ctx, services, userID, id)
	if err != nil {
		common.WriteJSON(w, statusCode, map[string]string{"error": err.Error()})
		return
	}

	common.WriteJSON(w, http.StatusOK, mapVPS(group, host, count))
}

func handleDeleteVPS(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	group, host, _, statusCode, err := loadOwnedVPS(ctx, services, userID, id)
	if err != nil {
		common.WriteJSON(w, statusCode, map[string]string{"error": err.Error()})
		return
	}

	if group.Status == domain.GroupStatusDeleted {
		common.WriteJSON(w, http.StatusOK, deleteVPSResponse{
			OK:     true,
			VPSID:  group.ID,
			Status: string(group.Status),
			State:  "deleted",
			TaskID: "",
		})
		return
	}

	if group.Status == domain.GroupStatusDeleting {
		common.WriteJSON(w, http.StatusOK, deleteVPSResponse{
			OK:     true,
			VPSID:  group.ID,
			Status: string(group.Status),
			State:  "already_deleting",
			TaskID: "",
		})
		return
	}

	instances, err := services.Instances.ListInstancesByGroup(ctx, group.ID, 1000)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
			continue
		}
		if strings.EqualFold(string(instance.Status), "creating") {
			common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "cannot delete vps while an instance is creating"})
			return
		}
	}

	group.Status = domain.GroupStatusDeleting
	group.ErrorMessage = "VPS teardown in progress"
	if err := services.Groups.SaveGroup(ctx, group); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	host.Status = domain.HostStatusDeleting
	host.ErrorMessage = "VPS teardown in progress"
	if err := services.Hosts.SaveHost(ctx, host); err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	queuedStop := 0
	queuedDestroy := 0
	liveCount := 0

	for _, instance := range instances {
		if instance == nil {
			continue
		}
		if instance.RetentionState == domain.RetentionStateDeleted {
			continue
		}
		if instance.Status == domain.InstanceStatusDeleted {
			continue
		}
		if instance.Status == domain.InstanceStatusMigrating {
			continue
		}
		if instance.Status == domain.InstanceStatusError {
			// Error instances can be directly destroyed.
		}

		liveCount++
		previousStatus := instance.Status
		instance.Status = domain.InstanceStatusMigrating
		instance.LastErrorMessage = "VPS teardown in progress"
		if err := services.Instances.SaveInstance(ctx, instance); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		if previousStatus == domain.InstanceStatusRunning {
			task := &domain.Task{
				Type:       domain.TaskTypeStopInstance,
				Status:     domain.TaskStatusPending,
				InstanceID: instance.ID,
				GroupID:    group.ID,
				HostID:     host.ID,
				MaxRetries: 3,
				Payload: map[string]any{
					"instance_id":         instance.ID,
					"group_id":            group.ID,
					"host_id":             host.ID,
					"reason":              "user_vps_delete",
					"full_backup_on_stop": true,
					"vps_teardown":        true,
				},
				IdempotencyKey: uniqueTaskKey("stop_instance", instance.ID),
			}
			if err := services.Tasks.SaveTask(ctx, task); err != nil {
				common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			queuedStop++
			continue
		}

		task := &domain.Task{
			Type:       domain.TaskTypeDestroyInstance,
			Status:     domain.TaskStatusPending,
			InstanceID: instance.ID,
			GroupID:    group.ID,
			HostID:     host.ID,
			MaxRetries: 3,
			Payload: map[string]any{
				"instance_id":   instance.ID,
				"group_id":      group.ID,
				"host_id":       host.ID,
				"reason":        "user_vps_delete",
				"delete_record": true,
				"vps_teardown":  true,
			},
			IdempotencyKey: uniqueTaskKey("destroy_instance", instance.ID),
		}
		if err := services.Tasks.SaveTask(ctx, task); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		queuedDestroy++
	}

	response := deleteVPSResponse{
		OK:                         true,
		VPSID:                      group.ID,
		Status:                     string(group.Status),
		State:                      "instance_teardown",
		TaskID:                     "",
		QueuedStopInstanceCount:    queuedStop,
		QueuedDestroyInstanceCount: queuedDestroy,
		WaitingInstanceTasks:       0,
		LiveInstanceCount:          liveCount,
	}

	if liveCount == 0 {
		task := &domain.Task{
			Type:       domain.TaskTypeDestroyGroup,
			Status:     domain.TaskStatusPending,
			GroupID:    group.ID,
			HostID:     host.ID,
			MaxRetries: 3,
			Payload: map[string]any{
				"group_id":      group.ID,
				"host_id":       host.ID,
				"reason":        "user_vps_delete",
				"delete_record": true,
			},
			IdempotencyKey: uniqueTaskKey("destroy_group", group.ID),
		}
		if err := services.Tasks.SaveTask(ctx, task); err != nil {
			common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		response.State = "group_destroy_queued"
		response.TaskID = task.ID
	}

	common.WriteJSON(w, http.StatusOK, response)
}

func handleGetVPSCredentials(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}

	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	group, host, _, statusCode, err := loadOwnedVPS(ctx, services, userID, id)
	if err != nil {
		common.WriteJSON(w, statusCode, map[string]string{"error": err.Error()})
		return
	}

	if host.AccessMode != domain.AccessModeSSH {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "vps credentials available only for ssh access_mode"})
		return
	}
	if strings.TrimSpace(host.SSHKey) == "" {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": "ssh private key is not ready"})
		return
	}

	// Sensitive material should never be cached by browser/proxy.
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.Header().Set("Pragma", "no-cache")

	publicKey := ""
	if signer, parseErr := ssh.ParsePrivateKey([]byte(host.SSHKey)); parseErr == nil {
		publicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	}
	common.WriteJSON(w, http.StatusOK, vpsCredentialsResponse{
		OK:                true,
		VPSID:             group.ID,
		GroupID:           group.ID,
		HostID:            host.ID,
		AccessMode:        string(host.AccessMode),
		IP:                host.IP,
		SSHUser:           host.SSHUser,
		SSHPort:           host.SSHPort,
		SSHPrivateKey:     host.SSHKey,
		SSHPublicKey:      publicKey,
		SSHPassword:       host.SSHPassword,
		SSHPasswordExists: strings.TrimSpace(host.SSHPassword) != "",
	})
}

func loadOwnedVPS(
	ctx context.Context,
	services service.Services,
	userID string,
	groupID string,
) (*domain.Group, *domain.Host, int, int, error) {
	group, err := services.Groups.GetGroup(ctx, groupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, 0, http.StatusNotFound, errors.New("vps not found")
		}
		return nil, nil, 0, http.StatusInternalServerError, err
	}
	if group.UserID != userID {
		return nil, nil, 0, http.StatusForbidden, errors.New("forbidden")
	}

	host, err := services.Hosts.GetHost(ctx, group.HostID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, 0, http.StatusNotFound, errors.New("vps host not found")
		}
		return nil, nil, 0, http.StatusInternalServerError, err
	}
	if host.UserID != userID {
		return nil, nil, 0, http.StatusForbidden, errors.New("forbidden")
	}

	instances, err := services.Instances.ListInstancesByGroup(ctx, group.ID, 1000)
	if err != nil {
		return nil, nil, 0, http.StatusInternalServerError, err
	}
	count := 0
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		if instance.RetentionState == domain.RetentionStateDeleted || instance.Status == domain.InstanceStatusDeleted {
			continue
		}
		count++
	}

	return group, host, count, 0, nil
}

func mapVPS(group *domain.Group, host *domain.Host, instanceCount int) vpsResponse {
	createdAt := group.CreatedAt
	updatedAt := group.UpdatedAt
	if host.CreatedAt.Before(createdAt) {
		createdAt = host.CreatedAt
	}
	if host.UpdatedAt.After(updatedAt) {
		updatedAt = host.UpdatedAt
	}

	kind := "legacy_unknown"
	owner := ""
	setup := host.SetupMode
	if setup == "" {
		setup = domain.HostSetupLegacy
	}
	if host.RuntimeProfile != nil {
		kind = host.RuntimeProfile.Kind
		owner = host.RuntimeProfile.OwnerUser
	} else if setup == domain.HostSetupAttach || setup == domain.HostSetupProviderRootless || setup == domain.HostSetupBootstrapRootless {
		kind = "pending_rootless"
	}
	errorMessage := strings.TrimSpace(host.ErrorMessage)
	if errorMessage == "" {
		errorMessage = strings.TrimSpace(group.ErrorMessage)
	}
	return vpsResponse{
		SetupMode: setup, RuntimeKind: kind, RuntimeOwner: owner,
		VPSID:          group.ID,
		GroupID:        group.ID,
		HostID:         host.ID,
		Name:           group.Name,
		AccessMode:     string(host.AccessMode),
		HostStatus:     string(host.Status),
		GroupStatus:    string(group.Status),
		IP:             host.IP,
		Provider:       host.Provider,
		ProviderHostID: host.ProviderHostID,
		Region:         host.Region,
		ProviderSize:   host.ProviderSize,
		ErrorMessage:   errorMessage,
		InstanceCount:  instanceCount,
		CreatedAt:      createdAt.UTC().Format(time.RFC3339),
		UpdatedAt:      updatedAt.UTC().Format(time.RFC3339),
	}
}

func normalizeAccessMode(raw string) domain.AccessMode {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "", "ssh":
		return domain.AccessModeSSH
	case "local":
		return domain.AccessModeLocal
	default:
		return ""
	}
}

func parseVPSPath(path string) (id string, subresource string, ok bool) {
	if !strings.HasPrefix(path, vpsItemPrefix) {
		return "", "", false
	}

	rest := strings.TrimPrefix(path, vpsItemPrefix)
	if rest == "" {
		return "", "", false
	}

	parts := strings.Split(rest, "/")
	switch len(parts) {
	case 1:
		if strings.TrimSpace(parts[0]) == "" {
			return "", "", false
		}
		return parts[0], "", true
	case 2:
		if strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return "", "", false
		}
		return parts[0], parts[1], true
	default:
		return "", "", false
	}
}

func uniqueTaskKey(prefix string, id string) string {
	return fmt.Sprintf("%s:%s:%d", prefix, id, time.Now().UnixNano())
}

func parseBoolQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
