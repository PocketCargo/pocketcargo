package domain

import "time"

type AccessMode string

const (
	AccessModeLocal AccessMode = "local"
	AccessModeSSH   AccessMode = "ssh"
)

type HostStatus string

const (
	HostStatusCreating     HostStatus = "creating"
	HostStatusProvisioning HostStatus = "provisioning"
	HostStatusRunning      HostStatus = "running"
	HostStatusStopped      HostStatus = "stopped"
	HostStatusDeleting     HostStatus = "deleting"
	HostStatusDeleted      HostStatus = "deleted"
	HostStatusError        HostStatus = "error"
)

const HostSetupLegacy = "legacy"
const HostSetupAttach = "attach_rootless"
const HostSetupProviderRootless = "provider_rootless"
const HostSetupBootstrapRootless = "bootstrap_rootless"

type Host struct {
	SetupMode         string
	ProviderBootstrap *ProviderBootstrapSpec
	RuntimeProfile    *HostRuntimeProfile
	ID                string
	Name              string
	Provider          string
	ProviderHostID    string
	Region            string
	ProviderSize      string
	UserID            string
	AccessMode        AccessMode
	IP                string
	SSHUser           string
	SSHPort           int
	SSHKey            string
	SSHPassword       string
	SSHKeyFingerprint string
	ConfigureSSH      bool
	Status            HostStatus
	ErrorMessage      string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// HostRuntimeProfile contains probed execution coordinates, never credentials.
type HostRuntimeProfile struct {
	Version      int    `json:"version"`
	MachineID    string `json:"machine_id,omitempty"`
	Kind         string `json:"kind"`
	OwnerUser    string `json:"owner_user"`
	OwnerUID     int    `json:"owner_uid"`
	OwnerGID     int    `json:"owner_gid"`
	HomeDir      string `json:"home_dir"`
	RuntimeDir   string `json:"runtime_dir"`
	DockerBinary string `json:"docker_binary"`
	DockerSocket string `json:"docker_socket"`
	InstanceRoot string `json:"instance_root"`
	ConfigRoot   string `json:"config_root"`
	StateRoot    string `json:"state_root"`
	ToolsImage   string `json:"tools_image,omitempty"`
}
