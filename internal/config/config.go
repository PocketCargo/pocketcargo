package config

import (
	"errors"
	"os"
	"time"

	"github.com/pocketcargo/pocketcargo/secretcodec"
)

const (
	defaultAppName      = "pocketcargo"
	defaultEdition      = "pocketcargo"
	defaultHTTPAddr     = "0.0.0.0:8090"
	defaultDataDir      = "./pb_data"
	defaultShutdownWait = 10 * time.Second
)

type Config struct {
	AppName                  string
	Edition                  string
	HTTPAddr                 string
	DataDir                  string
	ShutdownTimeout          time.Duration
	TaskPayloadEncryptionKey string
	BackupAgentHMACSecret    string
	UIDir                    string
	TLSCertFile              string
	TLSKeyFile               string
}

func Load() Config {
	return Config{
		AppName:                  envOrDefault("POCKETCARGO_APP_NAME", defaultAppName),
		Edition:                  envOrDefault("POCKETCARGO_EDITION", defaultEdition),
		HTTPAddr:                 envOrDefault("POCKETCARGO_HTTP_ADDR", defaultHTTPAddr),
		DataDir:                  envOrDefault("POCKETCARGO_DATA_DIR", defaultDataDir),
		ShutdownTimeout:          defaultShutdownWait,
		TaskPayloadEncryptionKey: os.Getenv("POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"),
		BackupAgentHMACSecret:    os.Getenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET"),
		UIDir:                    os.Getenv("POCKETCARGO_UI_DIR"),
		TLSCertFile:              os.Getenv("POCKETCARGO_TLS_CERT_FILE"),
		TLSKeyFile:               os.Getenv("POCKETCARGO_TLS_KEY_FILE"),
	}
}

func (c Config) Validate() error {
	if c.AppName == "" {
		return errors.New("app name is required")
	}
	if c.Edition == "" {
		return errors.New("edition is required")
	}
	if c.HTTPAddr == "" {
		return errors.New("http addr is required")
	}
	if c.DataDir == "" {
		return errors.New("data dir is required")
	}
	if !secretcodec.MasterKeyConfigured() {
		return errors.New("POCKETCARGO_MASTER_KEY, POCKETCARGO_MASTER_KEY_FILE, or the legacy POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY is required")
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return errors.New("POCKETCARGO_TLS_CERT_FILE and POCKETCARGO_TLS_KEY_FILE must be set together")
	}
	return nil
}

func envOrDefault(key string, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}
