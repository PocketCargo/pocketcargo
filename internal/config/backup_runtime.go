package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/settings"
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
	AdminURL           string
	AgentBinaryPath    string
	AgentDownloadURL   string
	AgentCachePath     string
	HMACSecret         string
	HMACSecretPrevious string
	Storage            BackupStorageConfig
}

func LoadBackupRuntime() BackupRuntimeConfig {
	downloadURL := loadAgentDownloadURL()
	return BackupRuntimeConfig{
		AdminURL:           strings.TrimRight(strings.TrimSpace(settings.Get(settings.KeyBackupAdminURL)), "/"),
		AgentBinaryPath:    resolveAgentBinaryPath(),
		AgentDownloadURL:   downloadURL,
		AgentCachePath:     resolveAgentCachePath(downloadURL),
		HMACSecret:         strings.TrimSpace(settings.Get(settings.KeyBackupHMACSecret)),
		HMACSecretPrevious: strings.TrimSpace(settings.Get(settings.KeyBackupHMACSecretPrevious)),
		Storage: BackupStorageConfig{
			Provider:       nonEmpty(settings.Get(settings.KeyBackupStorageProvider), "s3"),
			Bucket:         strings.TrimSpace(settings.Get(settings.KeyBackupStorageBucket)),
			ObjectPrefix:   strings.Trim(strings.TrimSpace(settings.Get(settings.KeyBackupStorageObjectPrefix)), "/"),
			Endpoint:       strings.TrimSpace(settings.Get(settings.KeyBackupStorageEndpoint)),
			Region:         strings.TrimSpace(settings.Get(settings.KeyBackupStorageRegion)),
			AccessKey:      strings.TrimSpace(settings.Get(settings.KeyBackupStorageAccessKey)),
			SecretKey:      strings.TrimSpace(settings.Get(settings.KeyBackupStorageSecretKey)),
			ForcePathStyle: settings.Bool(settings.KeyBackupStorageForcePath),
		},
	}
}

func loadAgentDownloadURL() string {
	if value := strings.TrimSpace(settings.Get(settings.KeyRuntimeAgentDownloadURL)); value != "" {
		return value
	}
	version := strings.TrimSpace(buildinfo.Version)
	if version == "" || version == "dev" || strings.Contains(version, "dev") {
		return DefaultAgentDownloadURL
	}
	return agentReleaseBaseURL + "/" + url.PathEscape(version) + "/pocketcargo-agent-linux-amd64"
}

func resolveAgentBinaryPath() string {
	if value := strings.TrimSpace(settings.Get(settings.KeyRuntimeAgentBinaryPath)); value != "" {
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
	if value := strings.TrimSpace(settings.Get(settings.KeyRuntimeAgentCachePath)); value != "" {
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

func nonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func ResolveEnvFilePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ".env"
	}
	return filepath.Clean(path)
}
