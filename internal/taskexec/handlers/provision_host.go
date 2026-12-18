package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
	localexec "github.com/pocketcargo/pocketcargo/internal/runtime/hostexec/local"
	sshexec "github.com/pocketcargo/pocketcargo/internal/runtime/hostexec/ssh"
	"github.com/pocketcargo/pocketcargo/internal/service"
)

var ErrUnsupportedAccessMode = errors.New("unsupported host access mode")

type ProvisionHostHandler struct {
	services   service.Services
	hookSource appkit.HostPreBootstrapHookSource
}

// NewProvisionHostHandler builds the handler. hookSource is consulted at
// Handle time for any registered pre-bootstrap hooks (e.g. provider
// dispatch). Pass nil when no provider hooks are used; the handler then
// runs the standard SSH/local bootstrap with no extension hook.
func NewProvisionHostHandler(services service.Services, hookSource appkit.HostPreBootstrapHookSource) Handler {
	return ProvisionHostHandler{services: services, hookSource: hookSource}
}

func (h ProvisionHostHandler) Type() domain.TaskType {
	return domain.TaskTypeProvisionHost
}

func (h ProvisionHostHandler) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil {
		return fmt.Errorf("missing task")
	}
	mode := stringFromPayload(task.Payload, "setup_mode")
	if h.services.Hosts != nil && task.HostID != "" {
		host, err := h.services.Hosts.GetHost(ctx, task.HostID)
		if err != nil {
			return err
		}
		if host.Status == domain.HostStatusDeleting || host.Status == domain.HostStatusDeleted {
			return nil
		}
		if host.SetupMode == domain.HostSetupAttach || host.SetupMode == domain.HostSetupProviderRootless || host.SetupMode == domain.HostSetupBootstrapRootless {
			mode = host.SetupMode
		}
	}
	if mode == domain.HostSetupBootstrapRootless {
		err := h.bootstrapRootless(ctx, task)
		if err != nil && ctx.Err() == nil {
			_ = h.markProvisionFailure(ctx, task, err.Error())
		}
		return err
	}
	if mode == domain.HostSetupAttach || mode == domain.HostSetupProviderRootless {
		var err error
		if mode == domain.HostSetupProviderRootless {
			err = h.prepareRootlessProvider(ctx, task)
		}
		if err == nil {
			err = h.attachRootless(ctx, task)
		}
		if err != nil && ctx.Err() == nil {
			_ = h.markProvisionFailure(ctx, task, err.Error())
		}
		return err
	}

	// Run any registered pre-bootstrap hooks (e.g. provider
	// dispatch). A hook can create the VM at a cloud provider and
	// write the resulting IP back onto the host record; the SSH
	// bootstrap below then re-reads the host and connects to that IP.
	if h.hookSource != nil {
		for _, hook := range h.hookSource.HostPreBootstrapHooks() {
			if hook == nil {
				continue
			}
			if err := hook(ctx, task.HostID); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return err
				}
				_ = h.markProvisionFailure(ctx, task, "pre-bootstrap hook failed: "+err.Error())
				return err
			}
		}
	}

	// Re-load the host after hooks so IP / SSH credentials a hook may
	// have written are picked up by the bootstrap path below.
	ip := stringFromPayload(task.Payload, "ip")
	sshUser := stringFromPayload(task.Payload, "ssh_user")
	sshPort := intFromPayload(task.Payload, "ssh_port")
	sshKey := stringFromPayload(task.Payload, "ssh_key")
	password := stringFromPayload(task.Payload, "password")
	if h.services.Hosts != nil && task.HostID != "" {
		if host, err := h.services.Hosts.GetHost(ctx, task.HostID); err == nil && host != nil {
			if host.IP != "" {
				ip = host.IP
			}
			if host.SSHUser != "" {
				sshUser = host.SSHUser
			}
			if host.SSHPort != 0 {
				sshPort = host.SSHPort
			}
			if host.SSHKey != "" {
				sshKey = host.SSHKey
			}
			if host.SSHPassword != "" {
				password = host.SSHPassword
			}
		}
	}

	input := hostexec.BootstrapInput{
		HostID:       task.HostID,
		GroupID:      task.GroupID,
		AccessMode:   stringFromPayload(task.Payload, "access_mode"),
		IP:           ip,
		SSHUser:      sshUser,
		SSHPort:      sshPort,
		SSHKey:       sshKey,
		Password:     password,
		ConfigureSSH: boolFromPayload(task.Payload, "configure_ssh"),
	}

	executor, err := selectExecutor(input.AccessMode)
	if err != nil {
		_ = h.markProvisionFailure(ctx, task, err.Error())
		return err
	}

	result, err := executor.Bootstrap(ctx, input)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		_ = h.markProvisionFailure(ctx, task, err.Error())
		return err
	}

	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if h.services.Hosts != nil && task.HostID != "" {
		host, hostErr := h.services.Hosts.GetHost(ctx, task.HostID)
		if hostErr == nil && host != nil {
			host.Status = domain.HostStatusRunning
			host.ErrorMessage = ""
			if result.PublicIP != "" {
				host.IP = result.PublicIP
			}
			if result.EffectiveUser != "" {
				host.SSHUser = result.EffectiveUser
			}
			if result.EffectivePort != 0 {
				host.SSHPort = result.EffectivePort
			}
			if result.GeneratedSSHKey != "" {
				host.SSHKey = result.GeneratedSSHKey
			}
			if result.GeneratedPassword != "" {
				host.SSHPassword = result.GeneratedPassword
			}
			if result.SSHKeyFingerprint != "" {
				host.SSHKeyFingerprint = result.SSHKeyFingerprint
			}
			if saveErr := h.services.Hosts.SaveHost(ctx, host); saveErr != nil {
				_ = h.markProvisionFailure(ctx, task, "save host after bootstrap failed: "+saveErr.Error())
				return saveErr
			}
			if installErr := agentexec.Install(ctx, host, config.LoadBackupRuntime()); installErr != nil && !errors.Is(installErr, agentexec.ErrAgentRuntimeDisabled) {
				_ = h.markProvisionFailure(ctx, task, "install agent after bootstrap failed: "+installErr.Error())
				return installErr
			}
		}
	}

	if h.services.Groups != nil && task.GroupID != "" {
		group, groupErr := h.services.Groups.GetGroup(ctx, task.GroupID)
		if groupErr == nil && group != nil {
			group.Status = domain.GroupStatusRunning
			group.ErrorMessage = ""
			if saveErr := h.services.Groups.SaveGroup(ctx, group); saveErr != nil {
				_ = h.markProvisionFailure(ctx, task, "save group after bootstrap failed: "+saveErr.Error())
				return saveErr
			}
		}
	}

	return err
}

func (h ProvisionHostHandler) markProvisionFailure(ctx context.Context, task *domain.Task, message string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if message == "" {
		message = "host provisioning failed"
	}

	if h.services.Hosts != nil && task.HostID != "" {
		host, err := h.services.Hosts.GetHost(ctx, task.HostID)
		if err == nil && host != nil && host.Status != domain.HostStatusDeleting && host.Status != domain.HostStatusDeleted {
			host.Status = domain.HostStatusError
			host.ErrorMessage = message
			_ = h.services.Hosts.SaveHost(ctx, host)
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	if h.services.Groups != nil && task.GroupID != "" {
		group, err := h.services.Groups.GetGroup(ctx, task.GroupID)
		if err == nil && group != nil && group.Status != domain.GroupStatusDeleting && group.Status != domain.GroupStatusDeleted {
			group.Status = domain.GroupStatusError
			group.ErrorMessage = message
			_ = h.services.Groups.SaveGroup(ctx, group)
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	return nil
}

func selectExecutor(accessMode string) (hostexec.Executor, error) {
	switch domain.AccessMode(accessMode) {
	case domain.AccessModeLocal:
		return localexec.New(), nil
	case domain.AccessModeSSH:
		return sshexec.New(), nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedAccessMode, accessMode)
	}
}

func stringFromPayload(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value, _ := payload[key].(string)
	return value
}

func intFromPayload(payload map[string]any, key string) int {
	if payload == nil {
		return 0
	}
	switch value := payload[key].(type) {
	case int:
		return value
	case int32:
		return int(value)
	case int64:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}

func boolFromPayload(payload map[string]any, key string) bool {
	if payload == nil {
		return false
	}
	value, ok := payload[key]
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return typed == "true" || typed == "1"
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		return false
	}
}

func nowUTC() *time.Time {
	value := time.Now().UTC()
	return &value
}
