package controlplaneinstall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func setupCaddy(ctx context.Context, opts Options, out interface{ Write([]byte) (int, error) }) error {
	if opts.TLSMode == ModeCaddyCert {
		gid := -1
		if caddyGroup, err := user.LookupGroup("caddy"); err == nil {
			if parsed, parseErr := strconv.Atoi(caddyGroup.Gid); parseErr == nil {
				gid = parsed
			}
		}
		if gid < 0 {
			if caddyUser, userErr := user.Lookup("caddy"); userErr == nil {
				if parsed, parseErr := strconv.Atoi(caddyUser.Gid); parseErr == nil {
					gid = parsed
				}
			}
		}
		if gid < 0 {
			return errors.New("caddy user or group not found; cannot grant access to the custom TLS key")
		}
		if err := ensureDirectoryIfMissing(CaddyCertDir, 0750, 0, gid); err != nil {
			return err
		}
		if err := installCertificateFiles(opts.CertFile, opts.KeyFile, CaddyCertDir, "pocketcargo.crt", "pocketcargo.key", 0, gid); err != nil {
			return err
		}
	}
	if err := ensureDirectoryIfMissing(CaddyDir, 0755, 0, 0); err != nil {
		return err
	}
	originalExists := false
	var originalContent string
	originalMode := os.FileMode(0644)
	originalUID, originalGID := 0, 0
	if info, err := os.Lstat(CaddyfilePath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("existing Caddyfile must be a regular file")
		}
		originalExists = true
		originalMode = info.Mode().Perm()
		if uid, gid, ownerErr := fileOwner(info); ownerErr == nil {
			originalUID, originalGID = uid, gid
		}
		payload, readErr := os.ReadFile(CaddyfilePath)
		if readErr != nil {
			return readErr
		}
		originalContent = string(payload)
		backupPath := fmt.Sprintf("%s.pocketcargo-backup-%s", CaddyfilePath, time.Now().UTC().Format("20060102T150405Z"))
		if err := writeFileAtomic(backupPath, payload, 0600, 0, 0); err != nil {
			return err
		}
		fmt.Fprintf(out, "Backed up existing Caddyfile to %s\n", backupPath)
	} else if !os.IsNotExist(err) {
		return err
	}

	desiredCaddyfile := managedCaddyBlock() + "\n"
	if originalExists && (caddyfileHasManagedBlock(originalContent) || !isDefaultCaddyfile(originalContent)) {
		desiredCaddyfile = caddyfileWithManagedBlock(originalContent)
	}
	desiredMode := originalMode
	desiredUID, desiredGID := originalUID, originalGID
	if !originalExists {
		desiredMode, desiredUID, desiredGID = 0644, 0, 0
	}

	if err := writeFileAtomic(CaddySitePath, []byte(RenderCaddyfile(opts)), 0644, 0, 0); err != nil {
		return err
	}
	if err := writeFileAtomic(CaddyfilePath, []byte(desiredCaddyfile), desiredMode, desiredUID, desiredGID); err != nil {
		return err
	}
	restoreCaddyfile := func() {
		if originalExists {
			_ = writeFileAtomic(CaddyfilePath, []byte(originalContent), originalMode, originalUID, originalGID)
		} else {
			_ = removeManagedPath(CaddyfilePath)
		}
	}
	if output, err := exec.CommandContext(ctx, "caddy", "validate", "--config", CaddyfilePath, "--adapter", "caddyfile").CombinedOutput(); err != nil {
		restoreCaddyfile()
		return fmt.Errorf("validate Caddyfile: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := runCommand(ctx, out, "systemctl", "enable", "caddy"); err != nil {
		restoreCaddyfile()
		return err
	}
	if err := runCommand(ctx, out, "systemctl", "restart", "caddy"); err != nil {
		restoreCaddyfile()
		_ = runCommand(ctx, out, "systemctl", "restart", "caddy")
		return err
	}
	return nil
}

func removeManagedCaddy(ctx context.Context, opts Options, out interface{ Write([]byte) (int, error) }) error {
	siteExists := false
	if info, err := os.Lstat(CaddySitePath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("managed Caddy site file is not a regular file")
		}
		siteExists = true
	} else if !os.IsNotExist(err) {
		return err
	}
	var caddyfileContent string
	caddyfileExists := false
	mode := os.FileMode(0644)
	uid, gid := 0, 0
	if info, err := os.Lstat(CaddyfilePath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("Caddyfile must be a regular file")
		}
		mode = info.Mode().Perm()
		if ownerUID, ownerGID, ownerErr := fileOwner(info); ownerErr == nil {
			uid, gid = ownerUID, ownerGID
		}
		payload, readErr := os.ReadFile(CaddyfilePath)
		if readErr != nil {
			return readErr
		}
		caddyfileContent = string(payload)
		caddyfileExists = true
	} else if !os.IsNotExist(err) {
		return err
	}
	remaining, hadBlock := caddyfileWithoutManagedBlock(caddyfileContent)
	if !siteExists && !hadBlock {
		if opts.NeedsPrivilegedPorts() {
			active, _ := serviceState(ctx, "caddy")
			if active || caddyfileHasActiveContent(caddyfileContent) {
				return errors.New("Caddy is active or has configured sites on ports 80/443; disable or reconfigure Caddy before using PocketCargo built-in HTTPS/HTTP")
			}
		}
		return nil
	}
	if opts.NeedsPrivilegedPorts() && caddyfileHasActiveContent(remaining) {
		return errors.New("Caddy still has other sites configured; disable or remove them before using PocketCargo built-in HTTPS/HTTP")
	}
	if siteExists {
		if err := removeManagedPath(CaddySitePath); err != nil {
			return err
		}
	}
	if !hadBlock && !caddyfileExists {
		return nil
	}
	if !caddyfileHasActiveContent(remaining) {
		if err := writeFileAtomic(CaddyfilePath, []byte("# PocketCargo installer: no active Caddy sites\n"), mode, uid, gid); err != nil {
			return err
		}
		_ = exec.CommandContext(ctx, "systemctl", "disable", "--now", "caddy").Run()
		return nil
	}
	if err := writeFileAtomic(CaddyfilePath, []byte(remaining), mode, uid, gid); err != nil {
		return err
	}
	if output, err := exec.CommandContext(ctx, "caddy", "validate", "--config", CaddyfilePath, "--adapter", "caddyfile").CombinedOutput(); err != nil {
		return fmt.Errorf("validate remaining Caddyfile after removing PocketCargo site: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := runCommand(ctx, out, "systemctl", "restart", "caddy"); err != nil {
		return err
	}
	return nil
}

func cleanupStaleCertificates(opts Options) error {
	for _, item := range []struct {
		remove bool
		path   string
	}{
		{opts.TLSMode != ModeGoCert, filepath.Join(TLSDir, "pocketcargo.crt")},
		{opts.TLSMode != ModeGoCert, filepath.Join(TLSDir, "pocketcargo.key")},
		{opts.TLSMode != ModeCaddyCert, filepath.Join(CaddyCertDir, "pocketcargo.crt")},
		{opts.TLSMode != ModeCaddyCert, filepath.Join(CaddyCertDir, "pocketcargo.key")},
	} {
		if item.remove {
			if err := removeManagedPath(item.path); err != nil {
				return err
			}
		}
	}
	return nil
}
