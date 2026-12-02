package agent

import (
	"fmt"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

func resolveEffectiveStorage(runtimeCfg config.RuntimeConfig, instance config.InstanceConfig) config.StorageConfig {
	storage := runtimeCfg.Storage

	if value := strings.TrimSpace(instance.Storage.ObjectPrefix); value != "" {
		storage.ObjectPrefix = value
	}

	if strings.TrimSpace(storage.Provider) == "" {
		storage.Provider = "s3"
	}
	if strings.TrimSpace(storage.ObjectPrefix) == "" {
		storage.ObjectPrefix = fmt.Sprintf("instances/%s", instance.InstanceID)
	}

	return storage
}
