package hostexec

import "context"

type BootstrapInput struct {
	HostID       string
	GroupID      string
	AccessMode   string
	IP           string
	SSHUser      string
	SSHPort      int
	SSHKey       string
	Password     string
	ConfigureSSH bool
}

type BootstrapResult struct {
	PublicIP             string
	EffectiveUser        string
	EffectivePort        int
	GeneratedSSHKey      string
	GeneratedPassword    string
	SSHKeyFingerprint    string
}

type Executor interface {
	Bootstrap(context.Context, BootstrapInput) (BootstrapResult, error)
}
