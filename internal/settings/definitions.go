package settings

import "github.com/pocketcargo/pocketcargo/internal/defaults"

// Kind describes how a setting is stored, validated, and rendered.
type Kind string

const (
	KindString   Kind = "string"
	KindSecret   Kind = "secret"
	KindBool     Kind = "bool"
	KindInt      Kind = "int"
	KindSelect   Kind = "select"
	KindTextArea Kind = "textarea"
)

// Setting keys. Keys are stable database identifiers; changing one requires
// re-encrypting any stored secret because the key is part of the AAD binding.
const (
	KeyDNSMode            = "dns.mode"
	KeyDNSCloudflareToken = "dns.cloudflare_token"
	KeyDNSZoneID          = "dns.cloudflare_zone_id"
	KeyDNSZoneName        = "dns.cloudflare_zone_name"
	KeyDNSTTL             = "dns.cloudflare_ttl"
	KeyDNSProxied         = "dns.cloudflare_proxied"

	KeyIngressEnabled      = "ingress.enabled"
	KeyIngressBaseDomain   = "ingress.base_domain"
	KeyIngressACMEEmail    = "ingress.acme_email"
	KeyIngressTraefikImage = "ingress.traefik_image"
	KeyIngressNetwork      = "ingress.docker_network"

	KeyBackupAdminURL            = "backup.admin_url"
	KeyBackupHMACSecret          = "backup.hmac_secret"
	KeyBackupHMACSecretPrevious  = "backup.hmac_secret_previous"
	KeyBackupStorageProvider     = "backup.storage_provider"
	KeyBackupStorageBucket       = "backup.storage_bucket"
	KeyBackupStorageObjectPrefix = "backup.storage_object_prefix"
	KeyBackupStorageEndpoint     = "backup.storage_endpoint"
	KeyBackupStorageRegion       = "backup.storage_region"
	KeyBackupStorageAccessKey    = "backup.storage_access_key"
	KeyBackupStorageSecretKey    = "backup.storage_secret_key"
	KeyBackupStorageForcePath    = "backup.storage_force_path_style"
	KeyBackupDailyRetentionCount = "backup.daily_full_retention_count"
	KeyBackupRoot                = "backup.root"
	KeyBackupContainerDataPaths  = "backup.container_data_paths"

	KeyProviderDigitalOceanToken         = "provider.digitalocean_token"
	KeyProviderDigitalOceanDefaultRegion = "provider.digitalocean.default_region"
	KeyProviderDigitalOceanDefaultSize   = "provider.digitalocean.default_size"
	KeyProviderDigitalOceanRegions       = "provider.digitalocean.regions"
	KeyProviderDigitalOceanSizes         = "provider.digitalocean.sizes"

	KeyRuntimeInstanceImage         = "runtime.instance_image"
	KeyRuntimeInstanceRootDir       = "runtime.instance_root_dir"
	KeyRuntimeVersionRetentionCount = "runtime.version_retention_count"
	KeyRuntimeOwner                 = "runtime.owner"
	KeyRuntimeLitestreamVersion     = "runtime.litestream_version"
	KeyRuntimeToolsImage            = "runtime.tools_image"
	KeyRuntimeVMInitOpsUser         = "runtime.vm_init_ops_user"
	KeyRuntimeVMInitScriptPath      = "runtime.vm_init_script_path"
	KeyRuntimeAgentDownloadURL      = "runtime.agent_download_url"
	KeyRuntimeAgentBinaryPath       = "runtime.agent_binary_path"
	KeyRuntimeAgentCachePath        = "runtime.agent_cache_path"
	KeyRuntimePrecheckWarnings      = "runtime.precheck_warnings"
	KeyRuntimePrecheckCPUCapacity   = "runtime.precheck_cpu_capacity_millicores"
	KeyRuntimePrecheckMemoryCap     = "runtime.precheck_memory_capacity_mb"
	KeyRuntimePrecheckDiskCap       = "runtime.precheck_disk_capacity_mb"
	KeyRuntimePrecheckDefaultCPU    = "runtime.precheck_default_cpu_millicores"
	KeyRuntimePrecheckDefaultMemory = "runtime.precheck_default_memory_mb"
	KeyRuntimePrecheckDefaultDisk   = "runtime.precheck_default_disk_mb"

	KeyReleaseBootstrapRelease        = "release.bootstrap_release"
	KeyReleaseManifest                = "release.manifest"
	KeyReleaseManifestSHA256          = "release.manifest_sha256"
	KeyReleaseCacheDir                = "release.cache_dir"
	KeyReleaseProviderBootstrapSpec   = "release.provider_bootstrap_manifest"
	KeyReleaseProviderReadyTimeoutSec = "release.provider_ready_timeout_sec"

	KeyCLIVerifyURLBase           = "cli.verify_url_base"
	KeyCLIAppURL                  = "cli.app_url"
	KeyCLIAuthTTLSeconds          = "cli.auth_ttl_seconds"
	KeyCLIAuthPollIntervalSeconds = "cli.auth_poll_interval_seconds"

	KeySSHConnectTimeoutSec      = "ssh.connect_timeout_sec"
	KeySSHBootstrapTimeoutSec    = "ssh.bootstrap_timeout_sec"
	KeySSHBootstrapRetryInterval = "ssh.bootstrap_retry_interval_sec"
	KeySSHCommandTimeoutSec      = "ssh.command_timeout_sec"
	KeyInstanceSSHConnectTimeout = "ssh.instance_connect_timeout_sec"
	KeyInstanceSSHCommandTimeout = "ssh.instance_command_timeout_sec"
)

const (
	defaultDigitalOceanRegions = "sfo3|US West — San Francisco\nnyc3|US East — New York\nsgp1|Singapore\nfra1|Europe — Frankfurt, Germany"
	defaultDigitalOceanSizes   = "s-1vcpu-512mb-10gb|512 MB RAM · 1 vCPU\ns-1vcpu-1gb|1 GB RAM · 1 vCPU\ns-1vcpu-2gb|2 GB RAM · 1 vCPU"
)

// Definition is the typed schema for one installation setting. The registry is
// the source of truth; the app_settings table stores only key/value rows.
type Definition struct {
	Key         string
	Group       string
	Label       string
	Description string
	Kind        Kind
	Default     string
	Options     []string
	Env         []string
	Placeholder string
}

// Group describes a settings page section.
type Group struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

var groups = []Group{
	{Key: "dns", Label: "DNS", Description: "Automatic DNS record management for instance domains."},
	{Key: "ingress", Label: "Instance ingress (Traefik)", Description: "Reverse proxy and automatic HTTPS for instance domains on managed hosts."},
	{Key: "backup", Label: "Backups", Description: "Backup-agent connectivity and object storage configuration."},
	{Key: "provider", Label: "Providers", Description: "Credentials used to provision managed hosts."},
	{Key: "runtime", Label: "Runtime", Description: "Defaults applied to newly created instances and hosts."},
	{Key: "release", Label: "Release & bootstrap", Description: "Installation assets used when preparing new hosts."},
	{Key: "ssh", Label: "SSH timeouts", Description: "Connection and command timeouts used by host operations."},
	{Key: "cli", Label: "CLI login", Description: "Verification URL and polling policy for command-line login sessions."},
}

var definitions = []Definition{
	// DNS
	{Key: KeyDNSMode, Group: "dns", Label: "DNS mode", Description: "How instance domains are managed when an instance is created.", Kind: KindSelect, Default: "none", Options: []string{"none", "manual", "cloudflare"}, Env: []string{"POCKETCARGO_DNS_MODE"}},
	{Key: KeyDNSCloudflareToken, Group: "dns", Label: "Cloudflare API token", Description: "API token with DNS edit access. Stored encrypted and never returned by the API.", Kind: KindSecret, Env: []string{"CF_API_TOKEN", "CLOUDFLARE_API_TOKEN"}, Placeholder: "Cloudflare API token"},
	{Key: KeyDNSZoneID, Group: "dns", Label: "Cloudflare zone ID", Description: "Optional zone ID; avoids a zone lookup at request time.", Kind: KindString, Env: []string{"CF_ZONE_ID"}},
	{Key: KeyDNSZoneName, Group: "dns", Label: "Cloudflare zone name", Description: "Zone name used when no zone ID is configured.", Kind: KindString, Env: []string{"CF_ZONE_NAME"}},
	{Key: KeyDNSTTL, Group: "dns", Label: "Cloudflare DNS TTL", Description: "TTL in seconds for managed A records.", Kind: KindInt, Default: "120", Env: []string{"CF_DNS_TTL"}},
	{Key: KeyDNSProxied, Group: "dns", Label: "Cloudflare proxied", Description: "Create proxied (orange-cloud) DNS records.", Kind: KindBool, Default: "true", Env: []string{"CF_DNS_PROXIED"}},

	// Ingress
	{Key: KeyIngressEnabled, Group: "ingress", Label: "Enable Traefik ingress", Description: "Install and route instance domains through Traefik on rootless hosts.", Kind: KindBool, Default: "true"},
	{Key: KeyIngressBaseDomain, Group: "ingress", Label: "Instance base domain", Description: "Optional suffix for automatic instance domains, for example dev.pocketcargo.app. Default domains are generated only when Cloudflare DNS is configured and can manage the base zone.", Kind: KindString, Placeholder: "dev.pocketcargo.app"},
	{Key: KeyIngressACMEEmail, Group: "ingress", Label: "ACME email", Description: "Contact email for Let's Encrypt certificate registration.", Kind: KindString, Placeholder: "ops@example.com"},
	{Key: KeyIngressTraefikImage, Group: "ingress", Label: "Traefik image", Description: "Container image used for the host ingress proxy.", Kind: KindString, Default: "traefik:v3.6"},
	{Key: KeyIngressNetwork, Group: "ingress", Label: "Traefik Docker network", Description: "Shared rootless Docker network connecting Traefik and instance containers.", Kind: KindString, Default: "pc-public"},

	// Backup
	{Key: KeyBackupAdminURL, Group: "backup", Label: "Backup agent admin URL", Description: "Control-plane URL reachable from managed hosts by the backup agent.", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_AGENT_ADMIN_URL"}},
	{Key: KeyBackupHMACSecret, Group: "backup", Label: "Backup agent HMAC secret", Description: "Shared secret used to sign agent requests. Stored encrypted.", Kind: KindSecret, Env: []string{"POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"}},
	{Key: KeyBackupHMACSecretPrevious, Group: "backup", Label: "Previous backup agent HMAC secret", Description: "Optional previous secret also accepted while rotating agents. Filled automatically with the prior current secret when the current secret changes; clear after all agents use the new secret. Stored encrypted.", Kind: KindSecret, Env: []string{"POCKETCARGO_BACKUP_AGENT_HMAC_SECRET_PREVIOUS"}},
	{Key: KeyBackupStorageProvider, Group: "backup", Label: "Storage provider", Description: "Object storage provider (currently s3).", Kind: KindString, Default: "s3", Env: []string{"POCKETCARGO_BACKUP_STORAGE_PROVIDER"}},
	{Key: KeyBackupStorageBucket, Group: "backup", Label: "Bucket", Description: "S3-compatible bucket name.", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_STORAGE_BUCKET"}},
	{Key: KeyBackupStorageObjectPrefix, Group: "backup", Label: "Object prefix", Description: "Key prefix inside the bucket used to namespace backups.", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_STORAGE_OBJECT_PREFIX"}},
	{Key: KeyBackupStorageEndpoint, Group: "backup", Label: "Endpoint", Description: "S3-compatible endpoint URL (for example R2 or MinIO).", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_STORAGE_ENDPOINT"}},
	{Key: KeyBackupStorageRegion, Group: "backup", Label: "Region", Description: "AWS region, or an optional region for other providers.", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_STORAGE_REGION"}},
	{Key: KeyBackupStorageAccessKey, Group: "backup", Label: "Access key ID", Description: "Object storage access key. Stored encrypted.", Kind: KindSecret, Env: []string{"POCKETCARGO_BACKUP_STORAGE_ACCESS_KEY"}},
	{Key: KeyBackupStorageSecretKey, Group: "backup", Label: "Secret access key", Description: "Object storage secret key. Stored encrypted.", Kind: KindSecret, Env: []string{"POCKETCARGO_BACKUP_STORAGE_SECRET_KEY"}},
	{Key: KeyBackupStorageForcePath, Group: "backup", Label: "Force path-style addressing", Description: "Required by MinIO and some S3-compatible services.", Kind: KindBool, Default: "false", Env: []string{"POCKETCARGO_BACKUP_STORAGE_FORCE_PATH_STYLE"}},
	{Key: KeyBackupDailyRetentionCount, Group: "backup", Label: "Daily full backups retained", Description: "Number of completed daily full backups kept per instance.", Kind: KindInt, Default: "7", Env: []string{"POCKETCARGO_DAILY_FULL_RETENTION_COUNT"}},
	{Key: KeyBackupRoot, Group: "backup", Label: "Local backup root", Description: "Local-mode backup directory (default ./pb_backups).", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_ROOT"}},
	{Key: KeyBackupContainerDataPaths, Group: "backup", Label: "Container data paths", Description: "Colon-separated container paths considered when backing up local instances.", Kind: KindString, Env: []string{"POCKETCARGO_BACKUP_CONTAINER_DATA_PATHS"}},

	// Providers
	{Key: KeyProviderDigitalOceanToken, Group: "provider", Label: "DigitalOcean API token", Description: "Token used to create and delete DigitalOcean Droplets. Stored encrypted.", Kind: KindSecret, Env: []string{"POCKETCARGO_DIGITALOCEAN_TOKEN", "POCKETCARGO_PRO_DIGITALOCEAN_TOKEN"}},
	{Key: KeyProviderDigitalOceanDefaultRegion, Group: "provider", Label: "Default DigitalOcean region", Description: "Default region slug selected on the VPS creation form (for example sgp1).", Kind: KindString, Default: "sgp1"},
	{Key: KeyProviderDigitalOceanDefaultSize, Group: "provider", Label: "Default DigitalOcean size", Description: "Default Droplet size slug selected on the VPS creation form (for example s-1vcpu-1gb).", Kind: KindString, Default: "s-1vcpu-1gb"},
	{Key: KeyProviderDigitalOceanRegions, Group: "provider", Label: "DigitalOcean regions", Description: "Regions offered on the VPS creation form. One per line as slug|Label.", Kind: KindTextArea, Default: defaultDigitalOceanRegions, Placeholder: "sgp1|Singapore"},
	{Key: KeyProviderDigitalOceanSizes, Group: "provider", Label: "DigitalOcean sizes", Description: "Droplet sizes offered on the VPS creation form. One per line as slug|Label.", Kind: KindTextArea, Default: defaultDigitalOceanSizes, Placeholder: "s-1vcpu-1gb|1 GB RAM · 1 vCPU"},

	// Runtime
	{Key: KeyRuntimeInstanceImage, Group: "runtime", Label: "Default PocketBase image", Description: "Image used when an instance does not specify a custom image.", Kind: KindString, Default: defaults.DefaultPocketBaseImage, Env: []string{"POCKETCARGO_INSTANCE_IMAGE"}},
	{Key: KeyRuntimeInstanceRootDir, Group: "runtime", Label: "Instance root directory", Description: "Root directory on managed hosts for instance data.", Kind: KindString, Default: "/opt/pocketcargo/instances", Env: []string{"POCKETCARGO_INSTANCE_ROOT_DIR"}},
	{Key: KeyRuntimeVersionRetentionCount, Group: "runtime", Label: "Version retention count", Description: "Number of old versions and generations retained per instance.", Kind: KindInt, Default: "3", Env: []string{"POCKETCARGO_VERSION_RETENTION_COUNT"}},
	{Key: KeyRuntimeOwner, Group: "runtime", Label: "Runtime owner", Description: "Ordinary host account that owns the rootless runtime.", Kind: KindString, Default: "pcops", Env: []string{"POCKETCARGO_RUNTIME_OWNER"}},
	{Key: KeyRuntimeLitestreamVersion, Group: "runtime", Label: "Litestream version", Description: "Litestream release installed on managed hosts.", Kind: KindString, Default: "0.5.8", Env: []string{"POCKETCARGO_LITESTREAM_VERSION"}},
	{Key: KeyRuntimeToolsImage, Group: "runtime", Label: "Runtime tools image", Description: "Optional pinned tools image used during rootless host preparation.", Kind: KindString, Env: []string{"POCKETCARGO_RUNTIME_TOOLS_IMAGE"}},
	{Key: KeyRuntimeVMInitOpsUser, Group: "runtime", Label: "Host ops user", Description: "Username for the dedicated ops account created on hosts (default pcops).", Kind: KindString, Default: "pcops", Env: []string{"POCKETCARGO_VM_INIT_OPS_USER"}},
	{Key: KeyRuntimeVMInitScriptPath, Group: "runtime", Label: "Custom host init script path", Description: "Optional local path to a custom host bootstrap script.", Kind: KindString, Env: []string{"POCKETCARGO_VM_INIT_SCRIPT_PATH"}},
	{Key: KeyRuntimeAgentDownloadURL, Group: "runtime", Label: "Agent download URL", Description: "Explicit URL used to download the backup-agent binary.", Kind: KindString, Env: []string{"POCKETCARGO_AGENT_DOWNLOAD_URL"}},
	{Key: KeyRuntimeAgentBinaryPath, Group: "runtime", Label: "Local agent binary path", Description: "Local backup-agent binary pushed to managed hosts.", Kind: KindString, Env: []string{"POCKETCARGO_AGENT_BINARY_PATH"}},
	{Key: KeyRuntimeAgentCachePath, Group: "runtime", Label: "Agent cache path", Description: "Local cache path for downloaded backup-agent binaries.", Kind: KindString, Env: []string{"POCKETCARGO_AGENT_CACHE_PATH"}},
	{Key: KeyRuntimePrecheckWarnings, Group: "runtime", Label: "Resource precheck warnings", Description: "Show capacity warnings when creating instances.", Kind: KindBool, Default: "true", Env: []string{"POCKETCARGO_INSTANCE_PRECHECK_WARNINGS"}},
	{Key: KeyRuntimePrecheckCPUCapacity, Group: "runtime", Label: "CPU capacity (millicores)", Description: "Optional total CPU capacity for preflight warnings.", Kind: KindInt, Env: []string{"POCKETCARGO_PRECHECK_CPU_CAPACITY_MILLICORES"}},
	{Key: KeyRuntimePrecheckMemoryCap, Group: "runtime", Label: "Memory capacity (MB)", Description: "Optional total memory capacity for preflight warnings.", Kind: KindInt, Env: []string{"POCKETCARGO_PRECHECK_MEMORY_CAPACITY_MB"}},
	{Key: KeyRuntimePrecheckDiskCap, Group: "runtime", Label: "Disk capacity (MB)", Description: "Optional total disk capacity for preflight warnings.", Kind: KindInt, Env: []string{"POCKETCARGO_PRECHECK_DISK_CAPACITY_MB"}},
	{Key: KeyRuntimePrecheckDefaultCPU, Group: "runtime", Label: "Default CPU (millicores)", Description: "Default CPU allocation used by preflight estimates.", Kind: KindInt, Env: []string{"POCKETCARGO_PRECHECK_DEFAULT_CPU_MILLICORES"}},
	{Key: KeyRuntimePrecheckDefaultMemory, Group: "runtime", Label: "Default memory (MB)", Description: "Default memory allocation used by preflight estimates.", Kind: KindInt, Env: []string{"POCKETCARGO_PRECHECK_DEFAULT_MEMORY_MB"}},
	{Key: KeyRuntimePrecheckDefaultDisk, Group: "runtime", Label: "Default disk (MB)", Description: "Default disk allocation used by preflight estimates.", Kind: KindInt, Env: []string{"POCKETCARGO_PRECHECK_DEFAULT_DISK_MB"}},

	// Release & bootstrap
	{Key: KeyReleaseBootstrapRelease, Group: "release", Label: "Bootstrap release", Description: "PocketCargo release version used for host bootstrap assets.", Kind: KindString, Env: []string{"POCKETCARGO_BOOTSTRAP_RELEASE"}},
	{Key: KeyReleaseManifest, Group: "release", Label: "Release manifest", Description: "Optional local path or HTTPS URL for the installation manifest.", Kind: KindString, Env: []string{"POCKETCARGO_RELEASE_MANIFEST"}},
	{Key: KeyReleaseManifestSHA256, Group: "release", Label: "Release manifest SHA256", Description: "Expected SHA-256 checksum for the release manifest.", Kind: KindString, Env: []string{"POCKETCARGO_RELEASE_MANIFEST_SHA256"}},
	{Key: KeyReleaseCacheDir, Group: "release", Label: "Release cache directory", Description: "Directory used to cache verified release assets.", Kind: KindString, Env: []string{"POCKETCARGO_RELEASE_CACHE_DIR"}},
	{Key: KeyReleaseProviderBootstrapSpec, Group: "release", Label: "Provider bootstrap manifest", Description: "Absolute path to a local provider bootstrap manifest.", Kind: KindString, Env: []string{"POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST"}},
	{Key: KeyReleaseProviderReadyTimeoutSec, Group: "release", Label: "Provider ready timeout (seconds)", Description: "How long to wait for rootless runtime SSH after provider first boot.", Kind: KindInt, Default: "1200", Env: []string{"POCKETCARGO_PROVIDER_READY_TIMEOUT_SEC"}},

	// CLI login
	{Key: KeyCLIVerifyURLBase, Group: "cli", Label: "CLI verification URL base", Description: "Override the full CLI login approval URL base (takes precedence over APP_URL).", Kind: KindString, Env: []string{"CLI_AUTH_VERIFY_URL_BASE"}},
	{Key: KeyCLIAppURL, Group: "cli", Label: "Frontend app URL", Description: "Base URL of the frontend app, used to build the CLI login approval link.", Kind: KindString, Env: []string{"APP_URL"}},
	{Key: KeyCLIAuthTTLSeconds, Group: "cli", Label: "CLI login session TTL (seconds)", Description: "How long a CLI auth session stays valid before expiry.", Kind: KindInt, Default: "600", Env: []string{"CLI_AUTH_TTL_SECONDS"}},
	{Key: KeyCLIAuthPollIntervalSeconds, Group: "cli", Label: "CLI poll interval (seconds)", Description: "How often the CLI polls for session approval.", Kind: KindInt, Default: "3", Env: []string{"CLI_AUTH_POLL_INTERVAL_SECONDS"}},

	// SSH timeouts
	{Key: KeySSHConnectTimeoutSec, Group: "ssh", Label: "Bootstrap SSH connect timeout (seconds)", Description: "TCP/SSH connection timeout for host bootstrap.", Kind: KindInt, Default: "10", Env: []string{"POCKETCARGO_SSH_CONNECT_TIMEOUT_SEC"}},
	{Key: KeySSHBootstrapTimeoutSec, Group: "ssh", Label: "Bootstrap ready timeout (seconds)", Description: "How long to wait for SSH to become reachable after boot.", Kind: KindInt, Default: "180", Env: []string{"POCKETCARGO_SSH_BOOTSTRAP_TIMEOUT_SEC"}},
	{Key: KeySSHBootstrapRetryInterval, Group: "ssh", Label: "Bootstrap retry interval (seconds)", Description: "Delay between SSH readiness checks.", Kind: KindInt, Default: "5", Env: []string{"POCKETCARGO_SSH_BOOTSTRAP_RETRY_INTERVAL_SEC"}},
	{Key: KeySSHCommandTimeoutSec, Group: "ssh", Label: "Bootstrap command timeout (seconds)", Description: "Per-command timeout during host bootstrap.", Kind: KindInt, Default: "1200", Env: []string{"POCKETCARGO_SSH_COMMAND_TIMEOUT_SEC"}},
	{Key: KeyInstanceSSHConnectTimeout, Group: "ssh", Label: "Instance SSH connect timeout (seconds)", Description: "Connection timeout for operational instance commands.", Kind: KindInt, Default: "10", Env: []string{"POCKETCARGO_INSTANCE_SSH_CONNECT_TIMEOUT_SEC"}},
	{Key: KeyInstanceSSHCommandTimeout, Group: "ssh", Label: "Instance SSH command timeout (seconds)", Description: "Per-command timeout for operational instance commands.", Kind: KindInt, Default: "90", Env: []string{"POCKETCARGO_INSTANCE_SSH_COMMAND_TIMEOUT_SEC"}},
}

func allDefinitions() []Definition { return definitions }

// Definitions returns a copy of the setting registry.
func Definitions() []Definition {
	out := make([]Definition, len(definitions))
	copy(out, definitions)
	return out
}

// Groups returns the ordered settings page sections.
func Groups() []Group {
	out := make([]Group, len(groups))
	copy(out, groups)
	return out
}

func lookup(key string) (Definition, bool) {
	for _, def := range definitions {
		if def.Key == key {
			return def, true
		}
	}
	return Definition{}, false
}

// providerTokenKey maps a provider name to its setting key when one is
// registered. Other providers can still fall back to environment variables.
func providerTokenKey(provider string) (string, bool) {
	switch provider {
	case "digitalocean":
		return KeyProviderDigitalOceanToken, true
	default:
		return "", false
	}
}
