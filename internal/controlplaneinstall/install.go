package controlplaneinstall

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func Install(ctx context.Context, opts Options, out io.Writer) (retErr error) {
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
		{AppDir, 0755, 0, 0},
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
	existingData, err := regularFileExists(filepath.Join(DataDir, "data.db"))
	if err != nil {
		return err
	}
	if err := validateMasterKeySetup(existingEnv, existingData); err != nil {
		return err
	}
	if keyFile := strings.TrimSpace(existingEnv["POCKETCARGO_MASTER_KEY_FILE"]); keyFile != "" {
		if err := validateMasterKeyFileForService(keyFile, uid, gid); err != nil {
			return err
		}
	}
	if existingData {
		hasUser, err := HasCoreUser(ctx, DataDir)
		if err != nil {
			return fmt.Errorf("inspect existing PocketCargo data: %w", err)
		}
		if hasUser && opts.AdminEmail != "" {
			return errors.New("existing PocketCargo user found; refusing to overwrite credentials during reinstall")
		}
	}
	envValues, err := MergeEnv(existingEnv, opts)
	if err != nil {
		return err
	}

	caddyActiveBefore, caddyEnabledBefore := serviceState(ctx, "caddy")
	if err := ensureInstalledCommands(ctx, out, opts); err != nil {
		return err
	}
	snapshot, err := takeInstallSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("prepare install rollback snapshot: %w", err)
	}
	// Preserve whether Caddy was running before any package installation or
	// configuration change; the snapshot's file state is captured afterward.
	snapshot.caddyActive = caddyActiveBefore
	snapshot.caddyEnabled = caddyEnabledBefore
	completed := false
	defer func() {
		if completed {
			snapshot.Cleanup()
			return
		}
		if !existingData {
			if created, checkErr := regularFileExists(filepath.Join(DataDir, "data.db")); checkErr == nil && created {
				snapshot.keepEnvFile = true
			}
		}
		if restoreErr := snapshot.Restore(ctx); restoreErr != nil {
			fmt.Fprintf(out, "warning: rollback failed: %v\n", restoreErr)
			retErr = errors.Join(retErr, fmt.Errorf("rollback failed: %w", restoreErr))
		}
		snapshot.Cleanup()
	}()

	if err := installBinary(opts.BinaryPath, BinaryInstallPath); err != nil {
		return err
	}
	if err := installUI(opts.UIArchivePath, UIDir); err != nil {
		return err
	}
	if opts.TLSMode == ModeGoCert {
		if err := ensureDirectory(filepath.Dir(TLSDir), 0755, 0, 0); err != nil {
			return err
		}
		if err := ensureDirectory(TLSDir, 0750, 0, gid); err != nil {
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
	if opts.UsesCaddy() {
		// Stop any previous control plane before Caddy takes over ports 80/443
		// when switching from a built-in HTTPS/HTTP installation.
		_ = exec.CommandContext(ctx, "systemctl", "stop", "pocketcargo.service").Run()
		if err := setupCaddy(ctx, opts, out); err != nil {
			return err
		}
	} else {
		if err := removeManagedCaddy(ctx, opts, out); err != nil {
			return err
		}
	}
	if err := cleanupStaleCertificates(opts); err != nil {
		return err
	}
	if opts.AdminEmail != "" {
		if active, _ := serviceState(ctx, "pocketcargo.service"); active {
			if err := runSystemctl(ctx, "stop", "pocketcargo.service"); err != nil {
				return fmt.Errorf("stop PocketCargo before creating the initial user: %w", err)
			}
		}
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
	completed = true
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
		fmt.Fprintf(out, "\n--- %s (managed import block) ---\n%s\n", CaddyfilePath, managedCaddyBlock())
		fmt.Fprintf(out, "\n--- %s ---\n%s", CaddySitePath, RenderCaddyfile(opts))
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

func rejectSymlinkComponents(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("managed path must be absolute: %s", path)
	}
	clean := filepath.Clean(path)
	current := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(clean, string(filepath.Separator)), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlinked managed path %s", current)
		}
	}
	return nil
}

func ensureDirectory(path string, mode os.FileMode, uid, gid int) error {
	if err := rejectSymlinkComponents(path); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("create directory %s: %w", path, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("managed path %s is not a real directory", path)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("set permissions on %s: %w", path, err)
	}
	if err := os.Chown(path, uid, gid); err != nil {
		return fmt.Errorf("set owner on %s: %w", path, err)
	}
	return nil
}

func ensureDirectoryIfMissing(path string, mode os.FileMode, uid, gid int) error {
	if err := rejectSymlinkComponents(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("managed path %s is not a real directory", path)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	return ensureDirectory(path, mode, uid, gid)
}

func writeFileAtomic(path string, content []byte, mode os.FileMode, uid, gid int) error {
	if err := rejectSymlinkComponents(filepath.Dir(path)); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlinked managed file %s", path)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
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

func regularFileExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%s must not be a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	return true, nil
}

func validateMasterKeySetup(existingEnv map[string]string, existingData bool) error {
	hasMaster := strings.TrimSpace(existingEnv["POCKETCARGO_MASTER_KEY"]) != "" ||
		strings.TrimSpace(existingEnv["POCKETCARGO_MASTER_KEY_FILE"]) != "" ||
		strings.TrimSpace(existingEnv["POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"]) != ""
	if existingData && !hasMaster {
		return errors.New("existing PocketCargo data found but no master key is configured; restore POCKETCARGO_MASTER_KEY or POCKETCARGO_MASTER_KEY_FILE before reinstalling")
	}
	if keyFile := strings.TrimSpace(existingEnv["POCKETCARGO_MASTER_KEY_FILE"]); keyFile != "" {
		info, err := os.Lstat(keyFile)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE %s is missing or not a regular file", keyFile)
		}
		payload, err := os.ReadFile(keyFile)
		if err != nil || strings.TrimSpace(string(payload)) == "" {
			return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE %s is not readable or is empty", keyFile)
		}
	}
	return nil
}

func validateMasterKeyFileForService(path string, uid, gid int) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE must be an absolute path: %s", path)
	}
	clean := filepath.Clean(path)
	for _, hidden := range []string{"/root", "/home", "/run/user"} {
		if clean == hidden || strings.HasPrefix(clean, hidden+string(filepath.Separator)) {
			return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE must not be under %s because the service runs with ProtectHome=true", hidden)
		}
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE %s is not accessible: %w", path, err)
	}
	clean = resolved
	for _, hidden := range []string{"/root", "/home", "/run/user"} {
		if clean == hidden || strings.HasPrefix(clean, hidden+string(filepath.Separator)) {
			return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE must not resolve under %s because the service runs with ProtectHome=true", hidden)
		}
	}
	info, err := os.Lstat(clean)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE %s must be a regular file", path)
	}
	if !serviceCanAccess(info, uid, gid, 04) {
		return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE %s is not readable by the pocketcargo service account; use root:pocketcargo mode 0640 or pocketcargo 0600", path)
	}
	current := string(filepath.Separator)
	parent := filepath.Dir(clean)
	for _, part := range strings.Split(strings.TrimPrefix(parent, string(filepath.Separator)), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		dirInfo, statErr := os.Lstat(current)
		if statErr != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE directory %s is not accessible", current)
		}
		if !serviceCanAccess(dirInfo, uid, gid, 01) {
			return fmt.Errorf("POCKETCARGO_MASTER_KEY_FILE directory %s is not traversable by the pocketcargo service account", current)
		}
	}
	return nil
}

func serviceCanAccess(info os.FileInfo, uid, gid int, want os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	perm := info.Mode().Perm()
	if int(stat.Uid) == uid {
		return perm&(want<<6) != 0
	}
	if int(stat.Gid) == gid {
		return perm&(want<<3) != 0
	}
	return perm&want != 0
}

func installBinary(source, destination string) error {
	payload, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read source binary: %w", err)
	}
	if len(payload) == 0 {
		return errors.New("source binary is empty")
	}
	return writeFileAtomic(destination, payload, 0755, 0, 0)
}

func installUI(archivePath, destination string) error {
	if err := rejectSymlinkComponents(AppDir); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(AppDir, ".ui-staging-")
	if err != nil {
		return fmt.Errorf("create UI staging directory: %w", err)
	}
	defer os.RemoveAll(staging)
	if err := ExtractUIArchive(archivePath, staging); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staging, "pc-config.js"), []byte("window.POCKETCARGO_CONFIG = { apiBaseURL: \"\" };\n"), 0644); err != nil {
		return fmt.Errorf("write same-origin pc-config.js: %w", err)
	}
	if err := os.Chmod(staging, 0755); err != nil {
		return err
	}
	if info, err := os.Lstat(destination); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("existing UI path is not a real directory")
		}
		if err := os.RemoveAll(destination); err != nil {
			return fmt.Errorf("remove existing UI directory: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(staging, destination); err != nil {
		return fmt.Errorf("activate UI files: %w", err)
	}
	return nil
}

func installCertificateFiles(certSource, keySource, targetDir, certName, keyName string, uid, gid int) error {
	if err := ensureDirectoryIfMissing(targetDir, 0750, uid, gid); err != nil {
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
	var expectedLeaf *x509.Certificate
	switch opts.TLSMode {
	case ModeGoCert:
		leaf, err := loadLeafCertificate(filepath.Join(TLSDir, "pocketcargo.crt"))
		if err != nil {
			return fmt.Errorf("load installed TLS certificate: %w", err)
		}
		expectedLeaf = leaf
	case ModeCaddyCert:
		leaf, err := loadLeafCertificate(filepath.Join(CaddyCertDir, "pocketcargo.crt"))
		if err != nil {
			return fmt.Errorf("load installed Caddy TLS certificate: %w", err)
		}
		expectedLeaf = leaf
	}
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if expectedLeaf != nil {
			lastErr = checkTLSHealth(ctx, opts.Domain, expectedLeaf)
			if lastErr == nil {
				return nil
			}
		} else {
			healthURL := "http://127.0.0.1:8090/healthz"
			switch opts.TLSMode {
			case ModeGoAuto, ModeHTTP:
				healthURL = "http://127.0.0.1:80/healthz"
			}
			client := &http.Client{
				Timeout: 2 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
			if err != nil {
				return err
			}
			if opts.TLSMode == ModeGoAuto {
				request.Host = opts.Domain
			}
			response, err := client.Do(request)
			if err == nil {
				status := response.StatusCode
				location := response.Header.Get("Location")
				response.Body.Close()
				if status == http.StatusOK {
					return nil
				}
				if opts.TLSMode == ModeGoAuto && status >= 300 && status < 400 {
					if validGoAutoRedirect(location, opts.Domain) {
						return nil
					}
					lastErr = fmt.Errorf("health check redirected to unexpected location %q", location)
				} else {
					lastErr = fmt.Errorf("health check returned HTTP %d", status)
				}
			} else {
				lastErr = err
			}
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
	return fmt.Errorf("control plane did not become healthy: %w (inspect with: systemctl status pocketcargo; journalctl -u pocketcargo -n 100)", lastErr)
}

func validGoAutoRedirect(location, domain string) bool {
	parsed, err := url.Parse(location)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	if !strings.EqualFold(parsed.Hostname(), domain) {
		return false
	}
	port := parsed.Port()
	return port == "" || port == "443"
}

func loadLeafCertificate(path string) (*x509.Certificate, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rest := payload
	for len(rest) > 0 {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remaining
		if block.Type == "CERTIFICATE" {
			return x509.ParseCertificate(block.Bytes)
		}
	}
	return nil, errors.New("no PEM certificate found")
}

func checkTLSHealth(ctx context.Context, domain string, expected *x509.Certificate) error {
	if expected == nil {
		return errors.New("expected TLS certificate is missing")
	}
	transport := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			ServerName:         domain,
			InsecureSkipVerify: true, // replaced by VerifyPeerCertificate below
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if len(rawCerts) == 0 {
					return errors.New("server presented no TLS certificate")
				}
				leaf, err := x509.ParseCertificate(rawCerts[0])
				if err != nil {
					return fmt.Errorf("parse served certificate: %w", err)
				}
				if !bytes.Equal(leaf.Raw, expected.Raw) {
					return errors.New("served certificate does not match the installed custom certificate")
				}
				now := time.Now()
				if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
					return errors.New("served certificate is not currently valid")
				}
				return leaf.VerifyHostname(domain)
			},
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://127.0.0.1:443/healthz", nil)
	if err != nil {
		return err
	}
	request.Host = domain
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned HTTP %d", response.StatusCode)
	}
	return nil
}
