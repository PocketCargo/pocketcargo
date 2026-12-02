package hostfs

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

// RemoveInstance is an explicit purge operation. It never follows symlink roots.
func RemoveInstance(ctx context.Context, host *domain.Host, id string) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9]{15}$`).MatchString(id) {
		return errors.New("invalid purge instance ID")
	}
	op, err := ForHost(host)
	if err != nil {
		return err
	}
	root := op.Layout().Root
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" || strings.ContainsAny(root, "\x00\r\n") {
		return errors.New("invalid purge root")
	}
	target := op.Layout().ForInstance(id).InstanceRoot
	script := `set -eu; p=` + shellescape.Quote(root) + `; while test "$p" != /; do test ! -L "$p"; p=$(dirname "$p"); done; rm -rf -- ` + shellescape.Quote(target)
	return op.RunCommand(ctx, script)
}
