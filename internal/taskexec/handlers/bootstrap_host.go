package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
	sshexec "github.com/pocketcargo/pocketcargo/internal/runtime/hostexec/ssh"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
)

const bootstrapOwner = "pcops"

// bootstrapRootless turns a fresh administrator-accessible VPS into a
// rootless host. The initial administrator credentials live in the encrypted
// host record until this method has finished; they are replaced by the
// generated runtime-owner key (and, when rotation is requested, a recovery
// password for the provider console).
func (h ProvisionHostHandler) bootstrapRootless(ctx context.Context, task *domain.Task) error {
	if h.services.Hosts == nil {
		return errors.New("bootstrap requires a host repository")
	}
	host, err := h.services.Hosts.GetHost(ctx, task.HostID)
	if err != nil {
		return err
	}
	if host.SetupMode != domain.HostSetupBootstrapRootless || host.AccessMode != domain.AccessModeSSH {
		return errors.New("bootstrap requires an SSH bootstrap host")
	}
	// A retry after host init may already have the runtime owner and profile
	// persisted. Do not run the administrator bootstrap again as pcops.
	if host.SSHUser == bootstrapOwner && host.RuntimeProfile != nil {
		return h.attachRootless(ctx, task)
	}
	if strings.TrimSpace(host.IP) == "" || strings.TrimSpace(host.SSHUser) == "" {
		return errors.New("bootstrap requires an address and initial administrator user")
	}
	if strings.TrimSpace(host.SSHKey) == "" && strings.TrimSpace(host.SSHPassword) == "" {
		return errors.New("bootstrap requires an initial password or private key")
	}

	manifest, err := releaseassets.FromEnvironment(buildinfo.Version).Read(ctx)
	if err != nil {
		return fmt.Errorf("resolve release assets for bootstrap: %w", err)
	}
	ownerKey, ownerPublicKey, err := hostexec.GenerateSSHKeyPair()
	if err != nil {
		return fmt.Errorf("generate runtime owner key: %w", err)
	}
	recoveryPassword, err := hostexec.GenerateOpsPassword()
	if err != nil {
		return fmt.Errorf("generate recovery password: %w", err)
	}
	adminScript, err := hostsetup.BuildBootstrapAdminScript(bootstrapOwner, []byte(ownerPublicKey), manifest.Binary.URL, manifest.Binary.SHA256)
	if err != nil {
		return err
	}
	adminCommand := hostexec.WrapBashCommand(adminScript)
	if host.SSHUser != "root" {
		adminCommand = "sudo -n " + adminCommand
	}
	adminRun, err := sshexec.Run(ctx, sshexec.RunInput{
		IP:                  host.IP,
		User:                host.SSHUser,
		Port:                host.SSHPort,
		SSHKey:              host.SSHKey,
		Password:            host.SSHPassword,
		ExpectedFingerprint: host.SSHKeyFingerprint,
		Command:             adminCommand,
		Timeout:             20 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("prepare rootless host: %w", err)
	}
	fingerprint := adminRun.Fingerprint
	if !strings.HasPrefix(fingerprint, "SHA256:") {
		return errors.New("bootstrap did not capture the SSH host fingerprint")
	}

	if _, err = sshexec.Run(ctx, sshexec.RunInput{
		IP:                  host.IP,
		User:                bootstrapOwner,
		Port:                host.SSHPort,
		SSHKey:              ownerKey,
		ExpectedFingerprint: fingerprint,
		Command:             hostsetup.BootstrapBinaryPath + " host init",
		Timeout:             20 * time.Minute,
	}); err != nil {
		return fmt.Errorf("run rootless host init: %w", err)
	}

	ownerHost := *host
	ownerHost.SSHUser = bootstrapOwner
	ownerHost.SSHKey = ownerKey
	ownerHost.SSHPassword = ""
	ownerHost.SSHKeyFingerprint = fingerprint
	ownerHost.RuntimeProfile = nil
	report, err := hostsetup.Probe(ctx, &ownerHost, manifest.ToolsImage)
	if err != nil {
		return fmt.Errorf("verify rootless runtime: %w", err)
	}
	if !report.RuntimeAvailable || report.Profile == nil {
		return errors.New("rootless runtime did not pass diagnostics after host init")
	}

	if host.ConfigureSSH {
		hardeningScript, err := hostsetup.BuildBootstrapHardeningScript(recoveryPassword)
		if err != nil {
			return err
		}
		hardeningCommand := hostexec.WrapBashCommand(hardeningScript)
		if host.SSHUser != "root" {
			hardeningCommand = "sudo -n " + hardeningCommand
		}
		if _, err = sshexec.Run(ctx, sshexec.RunInput{
			IP:                  host.IP,
			User:                host.SSHUser,
			Port:                host.SSHPort,
			SSHKey:              host.SSHKey,
			Password:            host.SSHPassword,
			ExpectedFingerprint: fingerprint,
			Command:             hardeningCommand,
			Timeout:             2 * time.Minute,
		}); err != nil {
			return fmt.Errorf("rotate bootstrap credentials: %w", err)
		}
	}

	host.SSHUser = bootstrapOwner
	host.SSHKey = ownerKey
	host.SSHPassword = ""
	if host.ConfigureSSH {
		host.SSHPassword = recoveryPassword
	}
	host.SSHKeyFingerprint = fingerprint
	host.RuntimeProfile = report.Profile
	host.ConfigureSSH = false
	host.Status = domain.HostStatusProvisioning
	host.ErrorMessage = ""
	if err = h.services.Hosts.SaveHost(ctx, host); err != nil {
		return fmt.Errorf("save bootstrapped host: %w", err)
	}
	return h.attachRootless(ctx, task)
}
