package vpsapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
	"golang.org/x/crypto/ssh"
)

type bootstrapRequest struct {
	Name                string `json:"name"`
	IP                  string `json:"ip"`
	SSHUser             string `json:"ssh_user"`
	SSHPort             int    `json:"ssh_port"`
	SSHKey              string `json:"ssh_key"`
	Password            string `json:"password"`
	ExpectedFingerprint string `json:"ssh_host_key_fingerprint"`
	RotateCredentials   *bool  `json:"rotate_credentials"`
	Local               bool   `json:"local"`
}

// handleBootstrapVPS prepares a fresh VPS before attaching its rootless
// runtime. The initial administrator credentials are retained in the encrypted
// host record only until the provisioning task replaces them with the generated
// runtime-owner key.
func handleBootstrapVPS(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, opts RegisterOptions) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	var req bootstrapRequest
	if err := common.DecodeJSON(r, &req); err != nil {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 200 {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required and must be at most 200 characters"})
		return
	}
	if req.SSHPort == 0 {
		req.SSHPort = 22
	}
	if req.SSHPort < 1 || req.SSHPort > 65535 {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "valid SSH port is required"})
		return
	}
	req.SSHUser = strings.TrimSpace(req.SSHUser)
	if req.SSHUser == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "local administrator SSH user is required"})
		return
	}
	if req.Local {
		if !opts.LocalHostEnabled {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "local host preparation is unavailable on this control plane"})
			return
		}
		req.IP = "127.0.0.1"
	} else {
		req.IP = strings.TrimSpace(req.IP)
		if net.ParseIP(req.IP) == nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "a valid SSH IP address is required"})
			return
		}
	}
	req.SSHKey = strings.TrimSpace(req.SSHKey)
	if (req.SSHKey == "") == (req.Password == "") {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "provide either an initial SSH private key or password"})
		return
	}
	if req.SSHKey != "" {
		if _, err := ssh.ParsePrivateKey([]byte(req.SSHKey)); err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "a valid unencrypted initial SSH private key is required"})
			return
		}
	}
	req.ExpectedFingerprint = strings.TrimSpace(req.ExpectedFingerprint)
	if req.ExpectedFingerprint != "" && !strings.HasPrefix(req.ExpectedFingerprint, "SHA256:") {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "expected SSH fingerprint must start with SHA256:"})
		return
	}
	rotate := true
	if req.RotateCredentials != nil {
		rotate = *req.RotateCredentials
	}
	if cfg := config.LoadBackupRuntime(); cfg.AdminURL == "" || cfg.HMACSecret == "" {
		common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "configure the backup-agent admin URL and HMAC secret before provisioning a host"})
		return
	}
	services, err := resolve()
	if err != nil || services.App == nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "application is not ready"})
		return
	}

	host := &domain.Host{
		UserID:            userID,
		Name:              req.Name,
		AccessMode:        domain.AccessModeSSH,
		IP:                req.IP,
		SSHUser:           req.SSHUser,
		SSHPort:           req.SSHPort,
		SSHKey:            req.SSHKey,
		SSHPassword:       req.Password,
		SSHKeyFingerprint: req.ExpectedFingerprint,
		ConfigureSSH:      rotate,
		SetupMode:         domain.HostSetupBootstrapRootless,
		Status:            domain.HostStatusProvisioning,
	}
	var group *domain.Group
	var task *domain.Task
	err = services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		existing, err := scoped.Hosts.ListHostsByUser(ctx, userID, 2000)
		if err != nil {
			return err
		}
		for _, other := range existing {
			if other.Status == domain.HostStatusDeleted || other.SetupMode != domain.HostSetupBootstrapRootless {
				continue
			}
			if other.AccessMode == domain.AccessModeSSH && req.Local && other.IP == "127.0.0.1" && other.SSHUser == req.SSHUser {
				return errors.New("this local bootstrap target is already attached or being attached")
			}
			if !req.Local && other.IP == req.IP && other.SSHPort == req.SSHPort && other.SSHUser == req.SSHUser {
				return errors.New("this bootstrap target is already attached or being attached")
			}
		}
		if err := scoped.Hosts.SaveHost(ctx, host); err != nil {
			return err
		}
		group = &domain.Group{UserID: userID, HostID: host.ID, Name: host.Name, Status: domain.GroupStatusProvisioning}
		if err := scoped.Groups.SaveGroup(ctx, group); err != nil {
			return err
		}
		task = &domain.Task{
			Type:           domain.TaskTypeProvisionHost,
			Status:         domain.TaskStatusPending,
			GroupID:        group.ID,
			HostID:         host.ID,
			MaxRetries:     2,
			Payload:        map[string]any{"setup_mode": domain.HostSetupBootstrapRootless},
			IdempotencyKey: uniqueTaskKey("bootstrap_rootless", group.ID),
		}
		return scoped.Tasks.SaveTask(ctx, task)
	})
	if err != nil {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprint(err)})
		return
	}
	common.WriteJSON(w, http.StatusCreated, createVPSResponse{
		OK: true, VPSID: group.ID, GroupID: group.ID, HostID: host.ID,
		Status: string(group.Status), TaskID: task.ID, AccessMode: string(host.AccessMode),
		Provisioner: domain.HostSetupBootstrapRootless,
	})
}
