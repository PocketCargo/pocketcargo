package instanceexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
)

// RemoveContainers discovers real container identities, not checkpoint coordinates.
// A full instance label is mandatory, including for legacy container names.
func RemoveContainers(ctx context.Context, host *domain.Host, instanceID, versionID string, versionNo int, purge bool) error {
	output, err := hostfs.Output(ctx, host, "docker ps --all --filter "+shellescape.Quote("label=pc.instance_id="+instanceID)+" --format '{{.Names}}'")
	if err != nil {
		return err
	}
	prefix := instanceruntime.ContainerName(instanceID, versionNo, 0, 0)
	legacy := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `(-g[0-9]+)?(-s[0-9]+)?$`)
	var names []string
	for _, name := range strings.Fields(output) {
		if err = validContainer(name); err != nil {
			return err
		}
		data, err := hostfs.Output(ctx, host, "docker inspect --format '{{json .}}' "+shellescape.Quote(name))
		if err != nil {
			return err
		}
		var info struct {
			Config struct{ Labels map[string]string }
			State  struct{ Running bool }
		}
		if json.Unmarshal([]byte(data), &info) != nil {
			return errors.New("invalid container cleanup metadata")
		}
		if info.Config.Labels["pc.instance_id"] != instanceID {
			return errors.New("container ownership changed before cleanup")
		}
		if !purge {
			label := info.Config.Labels["pc.version_id"]
			if label != "" {
				if label != versionID {
					continue
				}
			} else if !legacy.MatchString(name) {
				continue
			}
			if info.State.Running {
				return fmt.Errorf("refusing to prune running release container %s", name)
			}
		}
		names = append(names, name)
	}
	for _, name := range names {
		if purge {
			if _, err = hostfs.Output(ctx, host, "docker stop --time 30 "+shellescape.Quote(name)); err != nil {
				return err
			}
		}
		if _, err = hostfs.Output(ctx, host, "docker rm "+shellescape.Quote(name)); err != nil {
			return err
		}
	}
	return nil
}
