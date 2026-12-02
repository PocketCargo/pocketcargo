package vpsapi

import (
	"context"
	"net/http"
	"os"
	"strings"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

func createRootlessProviderHost(ctx context.Context, w http.ResponseWriter, services service.Services, userID string, req createVPSRequest) {
	if services.App == nil {
		common.WriteJSON(w, 503, map[string]string{"error": "application is not ready"})
		return
	}
	if strings.TrimSpace(os.Getenv("POCKETCARGO_DIGITALOCEAN_TOKEN")) == "" && strings.TrimSpace(os.Getenv("POCKETCARGO_PRO_DIGITALOCEAN_TOKEN")) == "" {
		common.WriteJSON(w, 400, map[string]string{"error": "configure POCKETCARGO_DIGITALOCEAN_TOKEN before provisioning"})
		return
	}
	spec, err := hostsetup.LoadProviderSpec(ctx)
	if err != nil {
		common.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	cfg := config.LoadBackupRuntime()
	if cfg.AdminURL == "" || cfg.HMACSecret == "" {
		common.WriteJSON(w, 400, map[string]string{"error": "configure backup-agent admin URL and HMAC secret before provisioning"})
		return
	}
	key, _, err := hostexec.GenerateSSHKeyPair()
	if err != nil {
		common.WriteJSON(w, 500, map[string]string{"error": "cannot generate runtime-owner SSH key"})
		return
	}
	host := &domain.Host{UserID: userID, Name: req.Name, Provider: req.Provider, Region: req.Region, ProviderSize: req.ProviderSize, AccessMode: domain.AccessModeSSH, SSHUser: spec.Owner, SSHPort: 22, SSHKey: key, SetupMode: domain.HostSetupProviderRootless, ProviderBootstrap: spec, Status: domain.HostStatusProvisioning}
	var group *domain.Group
	var task *domain.Task
	err = services.App.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		if err := services.Hosts.SaveHost(ctx, host); err != nil {
			return err
		}
		group = &domain.Group{UserID: userID, HostID: host.ID, Name: req.Name, Status: domain.GroupStatusProvisioning}
		if err := services.Groups.SaveGroup(ctx, group); err != nil {
			return err
		}
		task = &domain.Task{Type: domain.TaskTypeProvisionHost, Status: domain.TaskStatusPending, HostID: host.ID, GroupID: group.ID, MaxRetries: 3, Payload: map[string]any{"setup_mode": domain.HostSetupProviderRootless}, IdempotencyKey: uniqueTaskKey("provider_rootless", host.ID)}
		return services.Tasks.SaveTask(ctx, task)
	})
	if err != nil {
		common.WriteJSON(w, 500, map[string]string{"error": "cannot save provider host and provisioning task"})
		return
	}
	common.WriteJSON(w, 201, createVPSResponse{OK: true, VPSID: group.ID, GroupID: group.ID, HostID: host.ID, TaskID: task.ID, Status: string(group.Status), AccessMode: "ssh", Provisioner: domain.HostSetupProviderRootless})
}
