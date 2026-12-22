package vpsapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
	"golang.org/x/crypto/ssh"
)

type attachRequest struct {
	Name        string `json:"name"`
	AccessMode  string `json:"access_mode"`
	IP          string `json:"ip"`
	SSHUser     string `json:"ssh_user"`
	SSHPort     int    `json:"ssh_port"`
	SSHKey      string `json:"ssh_key"`
	Fingerprint string `json:"ssh_host_key_fingerprint"`
	ToolsImage  string `json:"tools_image"`
}

func attachHost(req attachRequest, userID string, localEnabled, requireFingerprint bool) (*domain.Host, string, error) {
	mode := domain.AccessMode(strings.TrimSpace(req.AccessMode))
	if mode != domain.AccessModeLocal && mode != domain.AccessModeSSH {
		return nil, "", errors.New("access_mode must be local or ssh")
	}
	host := &domain.Host{UserID: userID, Name: strings.TrimSpace(req.Name), AccessMode: mode, SetupMode: domain.HostSetupAttach, Status: domain.HostStatusProvisioning}
	if len(host.Name) > 200 {
		return nil, "", errors.New("host name is too long")
	}
	if mode == domain.AccessModeLocal {
		if !localEnabled {
			return nil, "", errors.New("local attachment requires native Linux; connect to the runtime owner using SSH")
		}
		if req.SSHUser != "" || req.SSHKey != "" || req.Fingerprint != "" || req.SSHPort != 0 {
			return nil, "", errors.New("local attachment does not accept SSH credentials")
		}
		host.IP = strings.TrimSpace(req.IP)
		if host.IP == "" {
			host.IP = "127.0.0.1"
		}
		if net.ParseIP(host.IP) == nil {
			return nil, "", errors.New("local advertised IP must be an IP address")
		}
	} else {
		host.IP = strings.TrimSpace(req.IP)
		host.SSHUser = strings.TrimSpace(req.SSHUser)
		host.SSHPort = req.SSHPort
		if host.SSHPort == 0 {
			host.SSHPort = 22
		}
		host.SSHKey = strings.TrimSpace(req.SSHKey)
		host.SSHKeyFingerprint = strings.TrimSpace(req.Fingerprint)
		if host.IP == "" || strings.ContainsAny(host.IP, "/\x00\r\n \t") || host.SSHPort < 1 || host.SSHPort > 65535 {
			return nil, "", errors.New("valid SSH address and port are required")
		}
		if host.SSHUser == "" || host.SSHUser == "root" {
			return nil, "", errors.New("connect as the dedicated ordinary runtime owner, not root")
		}
		if _, err := ssh.ParsePrivateKey([]byte(host.SSHKey)); err != nil {
			return nil, "", errors.New("a valid unencrypted runtime-owner SSH private key is required")
		}
		if requireFingerprint && !strings.HasPrefix(host.SSHKeyFingerprint, "SHA256:") {
			return nil, "", errors.New("probe and verify the SSH host fingerprint before attaching")
		}
	}
	tools := strings.TrimSpace(req.ToolsImage)
	if tools == "" {
		tools = strings.TrimSpace(settings.Get(settings.KeyRuntimeToolsImage))
	}
	if tools != "" {
		if err := dataio.ValidateToolsImage(tools); err != nil {
			return nil, "", err
		}
	}
	return host, tools, nil
}

func providerToolsImageAllowed(host *domain.Host, tools string) bool {
	if host == nil || host.SetupMode != domain.HostSetupProviderRootless || tools == "" {
		return true
	}
	if host.ProviderBootstrap != nil && tools == host.ProviderBootstrap.ToolsImage {
		return true
	}
	return host.RuntimeProfile != nil && tools == host.RuntimeProfile.ToolsImage
}

func handleAttachDoctor(ctx context.Context, w http.ResponseWriter, r *http.Request, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req attachRequest
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	host, tools, err := attachHost(req, userID, opts.LocalHostEnabled, false)
	if err != nil {
		common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	report, err := hostsetup.Probe(ctx, host, tools)
	if err != nil {
		common.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusOK, report)
}

func handleAttachVPS(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req attachRequest
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	host, tools, err := attachHost(req, userID, opts.LocalHostEnabled, true)
	if err != nil {
		common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if host.Name == "" {
		common.WriteJSON(w, 400, map[string]string{"error": "name is required"})
		return
	}
	if cfg := config.LoadBackupRuntime(); cfg.AdminURL == "" || cfg.HMACSecret == "" {
		common.WriteJSON(w, 400, map[string]string{"error": "configure the backup-agent admin URL and HMAC secret before attaching a host"})
		return
	}
	services, err := resolve()
	if err != nil || services.App == nil {
		common.WriteJSON(w, 503, map[string]string{"error": "application is not ready"})
		return
	}
	var group *domain.Group
	if !providerToolsImageAllowed(host, tools) {
		common.WriteJSON(w, 400, map[string]string{"error": "provider tools image is pinned by its bootstrap manifest"})
		return
	}
	var task *domain.Task
	err = services.App.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		existing, err := services.Hosts.ListHostsByUser(ctx, userID, 2000)
		if err != nil {
			return err
		}
		for _, other := range existing {
			if other.Status == domain.HostStatusDeleted || other.SetupMode != domain.HostSetupAttach {
				continue
			}
			same := host.AccessMode == domain.AccessModeLocal && other.AccessMode == domain.AccessModeLocal
			if host.AccessMode == domain.AccessModeSSH && other.AccessMode == domain.AccessModeSSH {
				same = host.SSHUser == other.SSHUser && host.SSHKeyFingerprint == other.SSHKeyFingerprint
			}
			if same {
				return errors.New("this runtime owner is already attached or being attached")
			}
		}
		if err = services.Hosts.SaveHost(ctx, host); err != nil {
			return err
		}
		group = &domain.Group{UserID: userID, HostID: host.ID, Name: host.Name, Status: domain.GroupStatusProvisioning}
		if err = services.Groups.SaveGroup(ctx, group); err != nil {
			return err
		}
		// Runtime credentials are stored only on the host. The task contains no
		// SSH key/password and never requests an administrator bootstrap script.
		task = &domain.Task{Type: domain.TaskTypeProvisionHost, Status: domain.TaskStatusPending, GroupID: group.ID, HostID: host.ID, MaxRetries: 2, Payload: map[string]any{"setup_mode": domain.HostSetupAttach, "tools_image": tools}, IdempotencyKey: uniqueTaskKey("attach_rootless", group.ID)}
		return services.Tasks.SaveTask(ctx, task)
	})
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprint(err)})
		return
	}
	common.WriteJSON(w, http.StatusCreated, createVPSResponse{OK: true, VPSID: group.ID, GroupID: group.ID, HostID: host.ID, Status: string(group.Status), TaskID: task.ID, AccessMode: string(host.AccessMode), Provisioner: "attach_rootless"})
}

func handleRetryAttachment(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	services, err := resolve()
	if err != nil || services.App == nil {
		common.WriteJSON(w, 503, map[string]string{"error": "application is not ready"})
		return
	}
	group, host, _, status, err := loadOwnedVPS(ctx, services, userID, id)
	if err != nil {
		common.WriteJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if (host.SetupMode != domain.HostSetupAttach && host.SetupMode != domain.HostSetupProviderRootless && host.SetupMode != domain.HostSetupBootstrapRootless) || host.Status != domain.HostStatusError {
		common.WriteJSON(w, 409, map[string]string{"error": "only an unfinished rootless attachment can be retried"})
		return
	}
	var req struct {
		ToolsImage string `json:"tools_image"`
	}
	if err = common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	tools := strings.TrimSpace(req.ToolsImage)
	if tools != "" {
		if err = dataio.ValidateToolsImage(tools); err != nil {
			common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
	}
	if !providerToolsImageAllowed(host, tools) {
		common.WriteJSON(w, 400, map[string]string{"error": "provider tools image is pinned by its bootstrap manifest"})
		return
	}
	var task *domain.Task
	err = services.App.RunInTransaction(func(tx pbcore.App) error {
		running, err := tx.FindRecordsByFilter("tasks", "host={:host} && type='provision_host' && (status='pending' || status='running')", "", 1, 0, dbx.Params{"host": host.ID})
		if err != nil {
			return err
		}
		if len(running) > 0 {
			return errors.New("attachment is already in progress")
		}
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		var loadErr error
		group, host, _, _, loadErr = loadOwnedVPS(ctx, services, userID, id)
		if loadErr != nil {
			return loadErr
		}
		if (host.SetupMode != domain.HostSetupAttach && host.SetupMode != domain.HostSetupProviderRootless && host.SetupMode != domain.HostSetupBootstrapRootless) || host.Status != domain.HostStatusError || group.Status == domain.GroupStatusDeleted || group.Status == domain.GroupStatusDeleting {
			return errors.New("attachment state changed; refresh before retrying")
		}
		host.Status = domain.HostStatusProvisioning
		host.ErrorMessage = ""
		group.Status = domain.GroupStatusProvisioning
		group.ErrorMessage = ""
		if err = services.Hosts.SaveHost(ctx, host); err != nil {
			return err
		}
		if err = services.Groups.SaveGroup(ctx, group); err != nil {
			return err
		}
		task = &domain.Task{Type: domain.TaskTypeProvisionHost, Status: domain.TaskStatusPending, HostID: host.ID, GroupID: group.ID, MaxRetries: 2, Payload: map[string]any{"setup_mode": host.SetupMode, "tools_image": tools}, IdempotencyKey: uniqueTaskKey("retry_attach", group.ID)}
		return services.Tasks.SaveTask(ctx, task)
	})
	if err != nil {
		common.WriteJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": task.ID, "vps_id": group.ID})
}
