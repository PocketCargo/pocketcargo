// Package hostruntime provides explicit host identity and Docker routing.
package hostruntime

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

const Rootless = "rootless"

// ErrRuntimeNotIntegrated prevents profiled hosts from using legacy executors
// while their container/data adapters are being migrated.
var ErrRuntimeNotIntegrated = errors.New("this operation has not yet been integrated with the host runtime profile")

func IsRootless(host *domain.Host) bool {
	return host != nil && host.RuntimeProfile != nil && host.RuntimeProfile.Kind == Rootless
}

func Validate(profile *domain.HostRuntimeProfile) error {
	if profile == nil || profile.Version != 1 || profile.Kind != Rootless {
		return errors.New("unsupported host runtime profile")
	}
	if profile.OwnerUID <= 0 || profile.OwnerGID < 0 || profile.OwnerUser == "" || profile.OwnerUser == "root" {
		return errors.New("rootless runtime requires an ordinary owner account")
	}
	if strings.ContainsAny(profile.OwnerUser, "/\x00\r\n") {
		return errors.New("invalid runtime owner")
	}
	expected := fmt.Sprintf("/run/user/%d", profile.OwnerUID)
	if profile.RuntimeDir != expected || profile.DockerSocket != path.Join(expected, "docker.sock") {
		return errors.New("Docker socket must belong to the runtime owner")
	}
	for _, value := range []string{profile.HomeDir, profile.DockerBinary, profile.InstanceRoot, profile.ConfigRoot, profile.StateRoot} {
		if !path.IsAbs(value) || path.Clean(value) != value || value == "/" || strings.ContainsAny(value, "\x00\r\n,:") {
			return errors.New("runtime paths must be clean absolute paths")
		}
	}
	if profile.HomeDir == "/root" {
		return errors.New("root home is not a rootless runtime home")
	}

	roots := []string{profile.InstanceRoot, profile.ConfigRoot, profile.StateRoot}
	overlap := func(a, b string) bool { return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") }
	for index, root := range roots {
		if root == profile.HomeDir || strings.HasPrefix(profile.HomeDir, root+"/") {
			return errors.New("runtime mounts must not expose the owner home")
		}
		for _, sensitive := range []string{path.Join(profile.HomeDir, ".ssh"), path.Join(profile.HomeDir, ".aws"), path.Join(profile.HomeDir, ".docker"), profile.RuntimeDir, profile.DockerBinary} {
			if overlap(root, sensitive) {
				return errors.New("runtime mounts must not expose credentials, binaries or sockets")
			}
		}
		for _, other := range roots[index+1:] {
			if overlap(root, other) {
				return errors.New("runtime instance, configuration and state mounts must be separate")
			}
		}
	}
	return nil
}
