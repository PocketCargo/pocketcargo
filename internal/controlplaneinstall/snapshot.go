package controlplaneinstall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

type snapshotEntry struct {
	path    string
	backup  string
	existed bool
	mode    os.FileMode
	uid     int
	gid     int
	isDir   bool
}

type installSnapshot struct {
	dir                string
	entries            []snapshotEntry
	pocketcargoActive  bool
	pocketcargoEnabled bool
	backupTimerActive  bool
	backupTimerEnabled bool
	caddyActive        bool
	caddyEnabled       bool
	keepEnvFile        bool
}

func snapshotPaths() []string {
	return []string{
		BinaryInstallPath,
		UIDir,
		EnvFile,
		MainUnitPath,
		BackupScriptPath,
		BackupUnitPath,
		BackupTimerPath,
		CaddyfilePath,
		CaddySitePath,
		filepath.Join(TLSDir, "pocketcargo.crt"),
		filepath.Join(TLSDir, "pocketcargo.key"),
		filepath.Join(CaddyCertDir, "pocketcargo.crt"),
		filepath.Join(CaddyCertDir, "pocketcargo.key"),
	}
}

func takeInstallSnapshot(ctx context.Context) (*installSnapshot, error) {
	dir, err := os.MkdirTemp("", "pocketcargo-install-backup-")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	snapshot := &installSnapshot{dir: dir}
	snapshot.pocketcargoActive, snapshot.pocketcargoEnabled = serviceState(ctx, "pocketcargo.service")
	snapshot.backupTimerActive, snapshot.backupTimerEnabled = serviceState(ctx, "pocketcargo-backup.timer")
	snapshot.caddyActive, snapshot.caddyEnabled = serviceState(ctx, "caddy")
	for index, path := range snapshotPaths() {
		entry, err := capturePath(path, filepath.Join(dir, fmt.Sprintf("entry-%02d", index)))
		if err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		snapshot.entries = append(snapshot.entries, entry)
	}
	return snapshot, nil
}

func serviceState(ctx context.Context, unit string) (active, enabled bool) {
	active = exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run() == nil
	enabled = exec.CommandContext(ctx, "systemctl", "is-enabled", "--quiet", unit).Run() == nil
	return active, enabled
}

func runSystemctl(ctx context.Context, args ...string) error {
	command := exec.CommandContext(ctx, "systemctl", args...)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
		}
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, message)
	}
	return nil
}

func capturePath(path, backup string) (snapshotEntry, error) {
	entry := snapshotEntry{path: path, backup: backup}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return entry, nil
	}
	if err != nil {
		return entry, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return entry, fmt.Errorf("refusing to snapshot symlink path %s", path)
	}
	uid, gid, err := fileOwner(info)
	if err != nil {
		return entry, err
	}
	entry.existed = true
	entry.mode = info.Mode()
	entry.uid = uid
	entry.gid = gid
	entry.isDir = info.IsDir()
	if entry.isDir {
		if err := copyTree(path, backup); err != nil {
			return entry, err
		}
	} else if info.Mode().IsRegular() {
		if err := copyRegularFile(path, backup, info.Mode().Perm()); err != nil {
			return entry, err
		}
		if err := os.Chown(backup, uid, gid); err != nil {
			return entry, err
		}
	} else {
		return entry, fmt.Errorf("refusing to snapshot special file %s", path)
	}
	return entry, nil
}

func fileOwner(info os.FileInfo) (int, int, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, errors.New("unable to read file ownership")
	}
	return int(stat.Uid), int(stat.Gid), nil
}

func copyTree(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink in managed path %s", source)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected directory at %s", source)
	}
	if err := os.MkdirAll(destination, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, child := range entries {
		sourceChild := filepath.Join(source, child.Name())
		destChild := filepath.Join(destination, child.Name())
		childInfo, err := os.Lstat(sourceChild)
		if err != nil {
			return err
		}
		if childInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink in managed path %s", sourceChild)
		}
		switch {
		case childInfo.IsDir():
			if err := copyTree(sourceChild, destChild); err != nil {
				return err
			}
		case childInfo.Mode().IsRegular():
			if err := copyRegularFile(sourceChild, destChild, childInfo.Mode().Perm()); err != nil {
				return err
			}
			if uid, gid, ownerErr := fileOwner(childInfo); ownerErr == nil {
				if err := os.Chown(destChild, uid, gid); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unsupported entry in managed path %s", sourceChild)
		}
	}
	uid, gid, err := fileOwner(info)
	if err != nil {
		return err
	}
	if err := os.Chmod(destination, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chown(destination, uid, gid)
}

func copyRegularFile(source, destination string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

func (s *installSnapshot) pathExisted(path string) bool {
	for _, entry := range s.entries {
		if entry.path == path {
			return entry.existed
		}
	}
	return false
}

func (s *installSnapshot) Restore(ctx context.Context) error {
	var errs []error
	// Stop units that may have been started by the failed install before
	// replacing binaries or removing unit files.
	for _, unit := range []string{"pocketcargo.service", "pocketcargo-backup.timer"} {
		if active, _ := serviceState(ctx, unit); active {
			if err := runSystemctl(ctx, "stop", unit); err != nil {
				if stillActive, _ := serviceState(ctx, unit); stillActive {
					errs = append(errs, fmt.Errorf("stop %s: %w", unit, err))
				}
			}
		}
	}
	if !s.pathExisted(MainUnitPath) {
		_ = runSystemctl(ctx, "disable", "pocketcargo.service")
	}
	if !s.pathExisted(BackupTimerPath) {
		_ = runSystemctl(ctx, "disable", "pocketcargo-backup.timer")
	}
	for _, entry := range s.entries {
		if entry.path == EnvFile && s.keepEnvFile {
			continue
		}
		if err := removeManagedPath(entry.path); err != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", entry.path, err))
			continue
		}
		if !entry.existed {
			continue
		}
		if entry.isDir {
			if err := copyTree(entry.backup, entry.path); err != nil {
				errs = append(errs, fmt.Errorf("restore %s: %w", entry.path, err))
			}
			continue
		}
		if err := copyRegularFile(entry.backup, entry.path, entry.mode.Perm()); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", entry.path, err))
			continue
		}
		if err := os.Chmod(entry.path, entry.mode.Perm()); err != nil {
			errs = append(errs, fmt.Errorf("chmod %s: %w", entry.path, err))
		}
		if err := os.Chown(entry.path, entry.uid, entry.gid); err != nil {
			errs = append(errs, fmt.Errorf("chown %s: %w", entry.path, err))
		}
	}
	if err := runSystemctl(ctx, "daemon-reload"); err != nil {
		errs = append(errs, err)
	}
	for _, unit := range []struct {
		name    string
		enabled bool
		active  bool
	}{
		{"pocketcargo.service", s.pocketcargoEnabled, s.pocketcargoActive},
		{"pocketcargo-backup.timer", s.backupTimerEnabled, s.backupTimerActive},
		{"caddy", s.caddyEnabled, s.caddyActive},
	} {
		if err := restoreServiceState(ctx, unit.name, unit.enabled, unit.active); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func restoreServiceState(ctx context.Context, unit string, enabled, active bool) error {
	var errs []error
	if enabled {
		if err := runSystemctl(ctx, "enable", unit); err != nil {
			if stillEnabled, _ := serviceState(ctx, unit); !stillEnabled {
				errs = append(errs, fmt.Errorf("enable %s: %w", unit, err))
			}
		}
	} else {
		if err := runSystemctl(ctx, "disable", unit); err != nil {
			if stillEnabled, _ := serviceState(ctx, unit); stillEnabled {
				errs = append(errs, fmt.Errorf("disable %s: %w", unit, err))
			}
		}
	}
	if active {
		if err := runSystemctl(ctx, "restart", unit); err != nil {
			errs = append(errs, fmt.Errorf("restart %s: %w", unit, err))
		}
	} else {
		if err := runSystemctl(ctx, "stop", unit); err != nil {
			if stillActive, _ := serviceState(ctx, unit); stillActive {
				errs = append(errs, fmt.Errorf("stop %s: %w", unit, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (s *installSnapshot) Cleanup() {
	if s == nil || s.dir == "" {
		return
	}
	_ = os.RemoveAll(s.dir)
}

func removeManagedPath(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(path)
	}
	if info.IsDir() {
		return os.RemoveAll(path)
	}
	return os.Remove(path)
}
