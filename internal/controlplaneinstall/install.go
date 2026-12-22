package controlplaneinstall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func Install(ctx context.Context, opts Options, out io.Writer) error {
	opts.Normalize()
	if err := opts.Validate(); err != nil {
		return err
	}
	if opts.DryRun {
		return RenderPlan(opts, out)
	}
	if err := VerifyChecksums(opts.ChecksumsPath, map[string]string{
		opts.BinaryPath:    filepath.Base(opts.BinaryPath),
		opts.UIArchivePath: filepath.Base(opts.UIArchivePath),
	}); err != nil {
		return err
	}
	if err := preflight(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Installing PocketCargo %s\n", opts.Version)
	uid, gid, err := ensureServiceUser(ctx)
	if err != nil {
		return err
	}
	for _, directory := range []struct {
		path string
		mode os.FileMode
		uid  int
		gid  int
	}{
		{AppDir, 0755, uid, gid},
		{DataDir, 0700, uid, gid},
		{BackupDir, 0700, 0, 0},
		{BackupLibDir, 0755, 0, 0},
	} {
		if err := ensureDirectory(directory.path, directory.mode, directory.uid, directory.gid); err != nil {
			return err
		}
	}

	existingEnv := map[string]string{}
	if payload, err := os.ReadFile(EnvFile); err == nil {
		existingEnv = ParseEnvFile(payload)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read existing env file: %w", err)
	}
	envValues, err := MergeEnv(existingEnv, opts)
	if err != nil {
		return err
	}

	if err := installBinary(opts.BinaryPath, BinaryInstallPath); err != nil {
		return err
	}
	uiBackup, err := installUI(opts.UIArchivePath, UIDir)
	if err != nil {
		return err
	}
	if opts.TLSMode == ModeGoCert {
		if err := ensureDirectory(filepath.Dir(TLSDir), 0755, 0, 0); err != nil {
			return err
		}
		if err := installCertificateFiles(opts.CertFile, opts.KeyFile, TLSDir, "pocketcargo.crt", "pocketcargo.key", 0, gid); err != nil {
			return err
		}
	}
	if err := writeFileAtomic(EnvFile, []byte(RenderEnvFile(envValues)), 0600, 0, 0); err != nil {
		return err
	}
	if err := writeFileAtomic(MainUnitPath, []byte(RenderSystemdUnit(opts)), 0644, 0, 0); err != nil {
		return err
	}
	if err := writeFileAtomic(BackupScriptPath, []byte(RenderBackupScript(opts)), 0755, 0, 0); err != nil {
		return err
	}
	if err := writeFileAtomic(BackupUnitPath, []byte(RenderBackupService()), 0644, 0, 0); err != nil {
		return err
	}
	if err := writeFileAtomic(BackupTimerPath, []byte(RenderBackupTimer()), 0644, 0, 0); err != nil {
		return err
	}
	if err := ensureInstalledCommands(ctx, out, opts); err != nil {
		return err
	}
	if opts.UsesCaddy() {
		if err := setupCaddy(ctx, opts, out); err != nil {
			return err
		}
	}
	if opts.AdminEmail != "" {
		if err := setupUser(ctx, opts, envValues, uid, gid); err != nil {
			return err
		}
	}
	if err := runCommand(ctx, out, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := runCommand(ctx, out, "systemctl", "enable", "pocketcargo.service"); err != nil {
		return err
	}
	if err := runCommand(ctx, out, "systemctl", "restart", "pocketcargo.service"); err != nil {
		return err
	}
	if err := runCommand(ctx, out, "systemctl", "enable", "pocketcargo-backup.timer"); err != nil {
		return err
	}
	if err := runCommand(ctx, out, "systemctl", "restart", "pocketcargo-backup.timer"); err != nil {
		return err
	}
	if opts.OpenFirewall && len(opts.FirewallPorts) > 0 {
		for _, port := range opts.FirewallPorts {
			if err := runCommand(ctx, out, "ufw", "allow", strings.TrimSpace(port)+"/tcp"); err != nil {
				fmt.Fprintf(out, "warning: could not update ufw for port %s: %v\n", port, err)
			}
		}
	}
	if err := waitForHealth(ctx, opts); err != nil {
		return err
	}
	if uiBackup != "" {
		_ = os.RemoveAll(uiBackup)
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "PocketCargo installation completed")
	fmt.Fprintf(out, "URL: %s\n", opts.PublicURL)
	fmt.Fprintln(out, "Service: systemctl status pocketcargo")
	fmt.Fprintf(out, "Environment: %s (0600)\n", EnvFile)
	fmt.Fprintf(out, "UI: %s\n", UIDir)
	fmt.Fprintf(out, "Backups: %s (daily, keep %d)\n", BackupDir, opts.BackupRetention)
	if opts.TLSMode == ModeCaddyAuto || opts.TLSMode == ModeGoAuto {
		fmt.Fprintln(out, "HTTPS certificate issuance may take a moment after DNS points to this server.")
	}
	return nil
}

func RenderPlan(opts Options, out io.Writer) error {
	fmt.Fprintf(out, "PocketCargo %s dry-run plan\n", opts.Version)
	fmt.Fprintf(out, "TLS mode: %s\n", opts.TLSMode)
	if opts.Domain != "" {
		fmt.Fprintf(out, "Domain: %s\n", opts.Domain)
	}
	fmt.Fprintf(out, "Public URL: %s\n", opts.PublicURL)
	fmt.Fprintf(out, "Install binary: %s\n", BinaryInstallPath)
	fmt.Fprintf(out, "Install UI: %s\n", UIDir)
	fmt.Fprintf(out, "Environment file: %s\n", EnvFile)
	fmt.Fprintf(out, "\n--- %s ---\n%s", MainUnitPath, RenderSystemdUnit(opts))
	if opts.UsesCaddy() {
		fmt.Fprintf(out, "\n--- %s ---\n%s", CaddyfilePath, RenderCaddyfile(opts))
	}
	fmt.Fprintf(out, "\n--- %s ---\n%s", BackupScriptPath, RenderBackupScript(opts))
	return nil
}

func preflight() error {
	if os.Geteuid() != 0 {
		return errors.New("installation requires root; run with sudo")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("systemd is required for this installer")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemctl is required for this installer")
	}
	return nil
}

func ensureServiceUser(ctx context.Context) (int, int, error) {
	if existing, err := user.Lookup(ServiceUser); err == nil {
		uid, uidErr := strconv.Atoi(existing.Uid)
		gid, gidErr := strconv.Atoi(existing.Gid)
		if uidErr != nil || gidErr != nil {
			return 0, 0, errors.New("invalid pocketcargo service user IDs")
		}
		return uid, gid, nil
	}
	shell := "/usr/sbin/nologin"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/false"
	}
	if _, err := exec.LookPath("useradd"); err != nil {
		return 0, 0, errors.New("useradd is required to create the pocketcargo service account")
	}
	command := exec.CommandContext(ctx, "useradd", "--system", "--user-group", "--home-dir", AppDir, "--shell", shell, "--no-create-home", ServiceUser)
	output, err := command.CombinedOutput()
	if err != nil {
		return 0, 0, fmt.Errorf("create pocketcargo service user: %w: %s", err, strings.TrimSpace(string(output)))
	}
	created, err := user.Lookup(ServiceUser)
	if err != nil {
		return 0, 0, err
	}
	uid, err := strconv.Atoi(created.Uid)
	if err != nil {
		return 0, 0, err
	}
	gid, err := strconv.Atoi(created.Gid)
	if err != nil {
		return 0, 0, err
	}
	return uid, gid, nil
}

func ensureDirectory(path string, mode os.FileMode, uid, gid int) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return fmt.Errorf("create directory %s: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("set permissions on %s: %w", path, err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("set owner on %s: %w", path, err)
	}
	return nil
}

func writeFileAtomic(path string, content []byte, mode os.FileMode, uid, gid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".pocketcargo-install-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tempName, mode); err != nil {
		return err
	}
	if err := os.Chown(tempName, uid, gid); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

func installBinary(source, destination string) error {
	payload, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read source binary: %w", err)
	}
	if len(payload) == 0 {
		return errors.New("source binary is empty")
	}
	if _, err := os.Stat(destination); err == nil {
		if existing, readErr := os.ReadFile(destination); readErr == nil {
			_ = writeFileAtomic(destination+".prev", existing, 0755, 0, 0)
		}
	}
	return writeFileAtomic(destination, payload, 0755, 0, 0)
}

func installUI(archivePath, destination string) (string, error) {
	staging, err := os.MkdirTemp(AppDir, ".ui-staging-")
	if err != nil {
		return "", fmt.Errorf("create UI staging directory: %w", err)
	}
	defer os.RemoveAll(staging)
	if err := ExtractUIArchive(archivePath, staging); err != nil {
		return "", err
	}
	backupPath := ""
	if _, err := os.Stat(destination); err == nil {
		backupPath = destination + ".prev"
		_ = os.RemoveAll(backupPath)
		if err := os.Rename(destination, backupPath); err != nil {
			return "", fmt.Errorf("backup existing UI: %w", err)
		}
	}
	if err := os.Chmod(staging, 0755); err != nil {
		return "", err
	}
	if err := os.Rename(staging, destination); err != nil {
		if backupPath != "" {
			_ = os.Rename(backupPath, destination)
		}
		return "", fmt.Errorf("activate UI files: %w", err)
	}
	return backupPath, nil
}

func installCertificateFiles(certSource, keySource, targetDir, certName, keyName string, uid, gid int) error {
	if err := ensureDirectory(targetDir, 0750, uid, gid); err != nil {
		return err
	}
	for _, item := range []struct {
		source string
		name   string
		mode   os.FileMode
	}{
		{certSource, certName, 0644},
		{keySource, keyName, 0640},
	} {
		info, err := os.Stat(item.source)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("TLS file %s must be a regular file", item.source)
		}
		payload, err := os.ReadFile(item.source)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(filepath.Join(targetDir, item.name), payload, item.mode, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

func ensureCommandAvailable(command string) bool {
	_, err := exec.LookPath(command)
	return err == nil
}

func installAptPackages(ctx context.Context, out io.Writer, packages ...string) error {
	if !ensureCommandAvailable("apt-get") {
		return fmt.Errorf("missing required commands %s and apt-get is unavailable; install them manually", strings.Join(packages, ", "))
	}
	if err := runCommand(ctx, out, "apt-get", "update", "-qq"); err != nil {
		return err
	}
	args := append([]string{"install", "-y", "-qq"}, packages...)
	return runCommandEnv(ctx, out, append(os.Environ(), "DEBIAN_FRONTEND=noninteractive"), "apt-get", args...)
}

func ensureInstalledCommands(ctx context.Context, out io.Writer, opts Options) error {
	var missing []string
	if !ensureCommandAvailable("sqlite3") {
		missing = append(missing, "sqlite3")
	}
	if opts.UsesCaddy() && !ensureCommandAvailable("caddy") {
		missing = append(missing, "caddy")
	}
	if len(missing) == 0 {
		return nil
	}
	fmt.Fprintf(out, "Installing required packages: %s\n", strings.Join(missing, ", "))
	return installAptPackages(ctx, out, missing...)
}

func setupCaddy(ctx context.Context, opts Options, out io.Writer) error {
	if opts.TLSMode == ModeCaddyCert {
		gid := 0
		if caddyGroup, err := user.LookupGroup("caddy"); err == nil {
			if parsed, parseErr := strconv.Atoi(caddyGroup.Gid); parseErr == nil {
				gid = parsed
			}
		} else if caddyUser, userErr := user.Lookup("caddy"); userErr == nil {
			if parsed, parseErr := strconv.Atoi(caddyUser.Gid); parseErr == nil {
				gid = parsed
			}
		}
		if err := installCertificateFiles(opts.CertFile, opts.KeyFile, CaddyCertDir, "pocketcargo.crt", "pocketcargo.key", 0, gid); err != nil {
			return err
		}
	}
	if err := ensureDirectory(CaddyDir, 0755, 0, 0); err != nil {
		return err
	}
	backupPath := ""
	if existing, err := os.ReadFile(CaddyfilePath); err == nil {
		if !strings.Contains(string(existing), "# Managed by PocketCargo installer") {
			backupPath = fmt.Sprintf("%s.pocketcargo-backup-%s", CaddyfilePath, time.Now().UTC().Format("20060102T150405Z"))
			if err := writeFileAtomic(backupPath, existing, 0644, 0, 0); err != nil {
				return err
			}
			fmt.Fprintf(out, "Backed up existing Caddyfile to %s\n", backupPath)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := writeFileAtomic(CaddyfilePath, []byte(RenderCaddyfile(opts)), 0644, 0, 0); err != nil {
		return err
	}
	if output, err := exec.CommandContext(ctx, "caddy", "validate", "--config", CaddyfilePath, "--adapter", "caddyfile").CombinedOutput(); err != nil {
		if backupPath != "" {
			_ = copyFile(backupPath, CaddyfilePath, 0644, 0, 0)
		}
		return fmt.Errorf("validate Caddyfile: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := runCommand(ctx, out, "systemctl", "enable", "caddy"); err != nil {
		return err
	}
	if err := runCommand(ctx, out, "systemctl", "restart", "caddy"); err != nil {
		if backupPath != "" {
			_ = copyFile(backupPath, CaddyfilePath, 0644, 0, 0)
			_ = runCommand(ctx, out, "systemctl", "restart", "caddy")
		}
		return err
	}
	return nil
}

func copyFile(source, destination string, mode os.FileMode, uid, gid int) error {
	payload, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return writeFileAtomic(destination, payload, mode, uid, gid)
}

func setupUser(ctx context.Context, opts Options, envValues map[string]string, uid, gid int) error {
	args := []string{"setup-user", "--dir", DataDir, "--email", opts.AdminEmail, "--password-stdin"}
	if opts.AdminName != "" {
		args = append(args, "--name", opts.AdminName)
	}
	environment := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			environment[key] = value
		}
	}
	for key, value := range envValues {
		environment[key] = value
	}
	environment["POCKETCARGO_ENV_FILE"] = "/dev/null"
	environment["HOME"] = AppDir
	environment["POCKETCARGO_DATA_DIR"] = DataDir
	env := make([]string, 0, len(environment))
	for key, value := range environment {
		env = append(env, key+"="+value)
	}
	command := exec.CommandContext(ctx, BinaryInstallPath, args...)
	command.Dir = AppDir
	command.Env = env
	command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), NoSetGroups: true}}
	command.Stdin = strings.NewReader(opts.AdminPassword + "\n")
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		return fmt.Errorf("create initial user: %w: %s", err, strings.TrimSpace(output.String()))
	}
	return nil
}

func runCommand(ctx context.Context, out io.Writer, name string, args ...string) error {
	return runCommandEnv(ctx, out, nil, name, args...)
}

func runCommandEnv(ctx context.Context, out io.Writer, env []string, name string, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		command.Env = env
	}
	command.Stdout = out
	command.Stderr = out
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s %s failed: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func waitForHealth(ctx context.Context, opts Options) error {
	healthURL := "http://127.0.0.1:8090/healthz"
	switch opts.TLSMode {
	case ModeGoAuto, ModeGoCert, ModeHTTP:
		healthURL = "http://127.0.0.1:80/healthz"
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err == nil {
			response.Body.Close()
			status := response.StatusCode
			if status == http.StatusOK || ((opts.TLSMode == ModeGoAuto || opts.TLSMode == ModeGoCert) && status >= 300 && status < 400) {
				return nil
			}
			lastErr = fmt.Errorf("health check returned HTTP %d", status)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if lastErr == nil {
		lastErr = errors.New("health check timed out")
	}
	return fmt.Errorf("control plane did not become healthy at %s: %w (inspect with: systemctl status pocketcargo; journalctl -u pocketcargo -n 100)", healthURL, lastErr)
}
