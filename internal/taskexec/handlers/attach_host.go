package handlers

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

func (h ProvisionHostHandler) attachRootless(ctx context.Context, task *domain.Task) error {
	if h.services.Hosts == nil || h.services.App == nil {
		return errors.New("attachment requires a saved host and application")
	}
	host, err := h.services.Hosts.GetHost(ctx, task.HostID)
	if err != nil {
		return err
	}
	validAttach := host.SetupMode == domain.HostSetupAttach && host.Provider == ""
	validProvider := host.SetupMode == domain.HostSetupProviderRootless && host.Provider == "digitalocean"
	validBootstrap := host.SetupMode == domain.HostSetupBootstrapRootless && host.Provider == ""
	if !validAttach && !validProvider && !validBootstrap {
		return errors.New("only explicitly rootless hosts use this workflow")
	}
	if host.AccessMode == domain.AccessModeSSH && !strings.HasPrefix(host.SSHKeyFingerprint, "SHA256:") {
		return errors.New("SSH host fingerprint must be verified before attachment")
	}
	preserveRecoveryPassword := validBootstrap
	tools := stringFromPayload(task.Payload, "tools_image")
	if validProvider {
		if host.ProviderBootstrap == nil {
			return errors.New("provider bootstrap snapshot missing")
		}
		tools = host.ProviderBootstrap.ToolsImage
		// An explicitly upgraded host keeps its newer pin; the bootstrap
		// snapshot remains a frozen record for initial provisioning.
		if host.RuntimeProfile != nil && host.RuntimeProfile.ToolsImage != "" {
			tools = host.RuntimeProfile.ToolsImage
		}
	}
	report, err := hostsetup.Probe(ctx, host, tools)
	if err != nil {
		return err
	}
	if !report.RuntimeAvailable || report.Profile == nil {
		failed := []string{}
		for _, check := range report.Checks {
			if !check.OK {
				failed = append(failed, check.Name)
			}
		}
		return fmt.Errorf("rootless prerequisites failed: %s; run host install/init as instructed", strings.Join(failed, ", "))
	}
	if err = dataio.ValidateToolsImage(report.Profile.ToolsImage); err != nil {
		return err
	}
	// Resolve identity on the actual machine, so local/SSH aliases cannot attach
	// two agents to the same owner and application/configuration directories.
	err = h.services.App.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		candidates, err := services.Hosts.ListHostsByUser(ctx, host.UserID, 2000)
		if err != nil {
			return err
		}
		for _, other := range candidates {
			if other.ID == host.ID || other.Status == domain.HostStatusDeleted || other.RuntimeProfile == nil {
				continue
			}
			p := other.RuntimeProfile
			if p.MachineID != "" && p.MachineID == report.Profile.MachineID && p.OwnerUID == report.Profile.OwnerUID && p.InstanceRoot == report.Profile.InstanceRoot {
				return errors.New("this machine and runtime owner are already attached")
			}
		}
		fresh, err := services.Hosts.GetHost(ctx, host.ID)
		if err != nil {
			return err
		}
		if fresh.Status == domain.HostStatusDeleted || fresh.Status == domain.HostStatusDeleting || !sameAttachment(fresh, host) {
			return errors.New("host changed during attachment")
		}
		fresh.RuntimeProfile = report.Profile
		if !preserveRecoveryPassword {
			fresh.SSHPassword = ""
		}
		fresh.ConfigureSSH = false
		if host.AccessMode == domain.AccessModeSSH {
			fresh.SSHKeyFingerprint = report.Fingerprint
		}
		fresh.Status = domain.HostStatusProvisioning
		fresh.ErrorMessage = ""
		if err = services.Hosts.SaveHost(ctx, fresh); err != nil {
			return err
		}
		*host = *fresh
		return nil
	})
	if err != nil {
		return err
	}
	// A host is not running merely because the Docker CLI exists.
	if err = agentexec.Install(ctx, host, config.LoadBackupRuntime()); err != nil {
		return fmt.Errorf("install rootless agent: %w", err)
	}
	return h.services.App.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := services.Hosts.GetHost(ctx, host.ID)
		if err != nil {
			return err
		}
		group, err := services.Groups.GetGroup(ctx, task.GroupID)
		if err != nil {
			return err
		}
		if fresh.Status == domain.HostStatusDeleted || fresh.Status == domain.HostStatusDeleting || !sameAttachment(fresh, host) || group.UserID != host.UserID || group.Status == domain.GroupStatusDeleted || group.HostID != fresh.ID {
			return errors.New("host detached during agent setup")
		}
		fresh.Status = domain.HostStatusRunning
		fresh.ErrorMessage = ""
		if !preserveRecoveryPassword {
			fresh.SSHPassword = ""
		}
		if err = services.Hosts.SaveHost(ctx, fresh); err != nil {
			return err
		}
		group.Status = domain.GroupStatusRunning
		group.ErrorMessage = ""
		if err = services.Groups.SaveGroup(ctx, group); err != nil {
			return err
		}
		for _, key := range []string{"ssh_key", "password"} {
			delete(task.Payload, key)
		}
		return services.Tasks.SaveTask(ctx, task)
	})
}

func sameAttachment(a, b *domain.Host) bool {
	return reflect.DeepEqual(a.ProviderBootstrap, b.ProviderBootstrap) && a.UserID == b.UserID && a.SetupMode == b.SetupMode && a.Provider == b.Provider && a.AccessMode == b.AccessMode && a.IP == b.IP && a.SSHUser == b.SSHUser && a.SSHPort == b.SSHPort && a.SSHKey == b.SSHKey && a.SSHKeyFingerprint == b.SSHKeyFingerprint
}
