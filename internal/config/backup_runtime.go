package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
)

const (
	DefaultAgentDownloadURL = "https://github.com/pocketcargo/pocketcargo/releases/download/dev/pocketcargo-agent-linux-amd64"
	agentReleaseBaseURL     = "https://github.com/pocketcargo/pocketcargo/releases/download"
)

type BackupStorageConfig struct {
	Provider       string
	Bucket         string
	ObjectPrefix   string
	Endpoint       string
	Region         string
	AccessKey      string
	SecretKey      string
	ForcePathStyle bool
}

type BackupRuntimeConfig struct {
	AdminURL         string
	AgentBinaryPath  string
	AgentDownloadURL string
	AgentCachePath   string
	HMACSecret       string
	Storage          BackupStorageConfig
}

func LoadBackupRuntime() BackupRuntimeConfig {
	downloadURL := loadAgentDownloadURL()
	return BackupRuntimeConfig{
		AdminURL:         strings.TrimRight(strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL")), "/"),
		AgentBinaryPath:  resolveAgentBinaryPath(),
		AgentDownloadURL: downloadURL,
		AgentCachePath:   resolveAgentCachePath(downloadURL),
		HMACSecret:       strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET")),
		Storage: BackupStorageConfig{
			Provider:       envOrDefault("POCKETCARGO_BACKUP_STORAGE_PROVIDER", "s3"),
			Bucket:         strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_STORAGE_BUCKET")),
			ObjectPrefix:   strings.Trim(strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_STORAGE_OBJECT_PREFIX")), "/"),
			Endpoint:       strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_STORAGE_ENDPOINT")),
			Region:         strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_STORAGE_REGION")),
			AccessKey:      strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_STORAGE_ACCESS_KEY")),
			SecretKey:      strings.TrimSpace(os.Getenv("POCKETCARGO_BACKUP_STORAGE_SECRET_KEY")),
			ForcePathStyle: envBool("POCKETCARGO_BACKUP_STORAGE_FORCE_PATH_STYLE"),
		},
	}
}

func loadAgentDownloadURL() string {
	if value := strings.TrimSpace(os.Getenv("POCKETCARGO_AGENT_DOWNLOAD_URL")); value != "" {
		return value
	}
	version := strings.TrimSpace(buildinfo.Version)
	if version == "" || version == "dev" || strings.Contains(version, "dev") {
		return DefaultAgentDownloadURL
	}
	return agentReleaseBaseURL + "/" + url.PathEscape(version) + "/pocketcargo-agent-linux-amd64"
}

func resolveAgentBinaryPath() string {
	if value := strings.TrimSpace(os.Getenv("POCKETCARGO_AGENT_BINARY_PATH")); value != "" {
		return value
	}
	candidates := []string{
		"./dist/pocketcargo-agent",
		"./bin/pocketcargo-agent",
		"/usr/local/bin/pocketcargo-agent",
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func resolveAgentCachePath(downloadURL string) string {
	if value := strings.TrimSpace(os.Getenv("POCKETCARGO_AGENT_CACHE_PATH")); value != "" {
		return filepath.Clean(value)
	}
	if strings.TrimSpace(downloadURL) == "" {
		return ""
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheRoot) == "" {
		cacheRoot = "."
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(downloadURL)))
	name := "pocketcargo-agent-" + hex.EncodeToString(sum[:8])
	return filepath.Join(cacheRoot, "pocketcargo", "agent-cache", name)
}

func envBool(key string) bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if raw == "" {
		return false
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		value, err := strconv.Atoi(raw)
		return err == nil && value != 0
	}
}

func ResolveEnvFilePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ".env"
	}
	return filepath.Clean(path)
}
