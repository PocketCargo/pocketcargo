package handlers

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
)

func (h ProvisionHostHandler) prepareRootlessProvider(ctx context.Context, task *domain.Task) error {
	if h.services.Hosts == nil {
		return errors.New("provider bootstrap requires saved host")
	}
	if h.hookSource == nil {
		return errors.New("provider provisioning hook unavailable")
	}
	for _, hook := range h.hookSource.HostPreBootstrapHooks() {
		if hook != nil {
			if err := hook(ctx, task.HostID); err != nil {
				return err
			}
		}
	}
	host, err := h.services.Hosts.GetHost(ctx, task.HostID)
	if err != nil {
		return err
	}
	if host.Status == domain.HostStatusDeleting || host.Status == domain.HostStatusDeleted {
		return errors.New("host is being deleted")
	}
	before := *host
	fingerprint, readyErr := hostsetup.WaitProviderSSH(ctx, host)
	host.SSHKeyFingerprint = fingerprint
	// Pin the first observed identity even if a later download/init step fails.
	if host.SSHKeyFingerprint != "" && host.SSHKeyFingerprint != before.SSHKeyFingerprint {
		fresh, err := h.services.Hosts.GetHost(ctx, host.ID)
		if err != nil {
			return err
		}
		if !sameAttachment(fresh, &before) || fresh.Status == domain.HostStatusDeleting || fresh.Status == domain.HostStatusDeleted {
			return errors.New("provider host changed during initialization")
		}
		fresh.SSHKeyFingerprint = host.SSHKeyFingerprint
		if err = h.services.Hosts.SaveHost(ctx, fresh); err != nil {
			return err
		}
	}
	if readyErr != nil {
		return readyErr
	}
	_, err = hostsetup.InitializeProvider(ctx, host)
	return err
}
