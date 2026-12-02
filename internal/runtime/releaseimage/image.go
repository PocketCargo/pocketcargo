package releaseimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
)

// Pin pulls before downtime and records a registry digest, never a mutable tag
// or a host-only image ID that could not be pulled on a replacement host.
func Pin(ctx context.Context, host *domain.Host, reference string) (string, error) {
	if _, err := hostfs.Output(ctx, host, "docker pull "+shellescape.Quote(reference)+" >/dev/null"); err != nil {
		return "", fmt.Errorf("pull release image: %w", err)
	}
	if strings.Contains(reference, "@sha256:") {
		return reference, nil
	}
	return inspectDigest(ctx, host, reference)
}

// Current pins the image actually used by the old container, even if its tag
// has moved since the container was created.
func Current(ctx context.Context, host *domain.Host, container, reference string) (string, error) {
	if container == "" {
		return Pin(ctx, host, reference)
	}
	id, err := hostfs.Output(ctx, host, "docker inspect --format '{{.Image}}' "+shellescape.Quote(container))
	if err != nil {
		return "", fmt.Errorf("inspect previous container image: %w", err)
	}
	return inspectDigest(ctx, host, strings.TrimSpace(id))
}

func inspectDigest(ctx context.Context, host *domain.Host, reference string) (string, error) {
	output, err := hostfs.Output(ctx, host, "docker image inspect --format '{{json .RepoDigests}}' "+shellescape.Quote(reference))
	if err != nil {
		return "", err
	}
	var digests []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &digests); err != nil {
		return "", fmt.Errorf("read image digest: %w", err)
	}
	for _, digest := range digests {
		parts := strings.Split(digest, "@sha256:")
		if len(parts) == 2 && parts[0] != "" && len(parts[1]) == 64 && len(digest) <= 512 {
			return digest, nil
		}
	}
	return "", errors.New("image has no registry digest; publish the image to a registry before deploying it")
}
