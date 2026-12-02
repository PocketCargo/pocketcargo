package platform

import (
	"os"
	"strings"
)

const envContainerOverride = "POCKETCARGO_IN_CONTAINER"

var containerMarkers = []string{
	"docker",
	"containerd",
	"kubepods",
	"podman",
}

// InContainer reports whether the current process likely runs in a container.
//
// Override with POCKETCARGO_IN_CONTAINER=true|false when the default detection
// is not accurate for the current runtime.
func InContainer() bool {
	if forced, ok := parseBoolEnv(envContainerOverride); ok {
		return forced
	}

	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}

	data, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}

	content := strings.ToLower(string(data))
	for _, marker := range containerMarkers {
		if strings.Contains(content, marker) {
			return true
		}
	}

	return false
}

func parseBoolEnv(name string) (bool, bool) {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(name)))
	switch raw {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}
