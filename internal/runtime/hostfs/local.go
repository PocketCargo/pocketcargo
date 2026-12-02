package hostfs

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

type localOperator struct{}

func (localOperator) WriteFile(ctx context.Context, path string, content []byte, mode os.FileMode) error {
	if path == "" {
		return fmt.Errorf("hostfs: path is required")
	}
	if mode == 0 {
		mode = 0o644
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("hostfs: mkdir parent: %w", err)
	}
	if err := os.WriteFile(path, content, mode); err != nil {
		return fmt.Errorf("hostfs: write file: %w", err)
	}
	return nil
}

func (localOperator) RunCommand(ctx context.Context, command string) error {
	if command == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("hostfs local command failed: %w (output: %s)", err, string(out))
	}
	return nil
}
