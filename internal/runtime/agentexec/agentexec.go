package agentexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketbase/pocketbase/tools/security"

	agentcfg "github.com/pocketcargo/pocketcargo/internal/agent/config"
	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"github.com/pocketcargo/pocketcargo/internal/settings"
	"golang.org/x/crypto/ssh"
)

const (
	remoteBinaryPath   = "/usr/local/bin/pocketcargo-agent"
	remoteConfigPath   = "/etc/pocketcargo/backup-agent/config.json"
	remoteInstanceDir  = "/etc/pocketcargo/backup-agent/instances"
	remoteStateDir     = "/var/lib/pocketcargo/backup-agent"
	remoteServicePath  = "/etc/systemd/system/pocketcargo-agent.service"
	defaultSSHUser     = "pcops"
	defaultSSHPort     = 22
	defaultConnectWait = 10 * time.Second
	defaultCommandWait = 10 * time.Minute
	defaultDailyRetain = 7
)

var ErrAgentRuntimeDisabled = errors.New("backup-agent runtime is not configured")
var ErrAgentHostUnmanageable = errors.New("host is not manageable for backup-agent operations")

type sshCommandRequest struct {
	Endpoint        string
	User            string
	Command         string
	AuthMethod      ssh.AuthMethod
	HostKeyCallback ssh.HostKeyCallback
	ConnectTimeout  time.Duration
	CommandTimeout  time.Duration
	Stdin           []byte
}

type runtime struct {
	host *domain.Host
}

func RuntimeEnabled(cfg corecfg.BackupRuntimeConfig) (bool, string) {
	if strings.TrimSpace(cfg.AdminURL) == "" {
		return false, "POCKETCARGO_BACKUP_AGENT_ADMIN_URL is not configured"
	}
	if strings.TrimSpace(cfg.HMACSecret) == "" {
		return false, "POCKETCARGO_BACKUP_AGENT_HMAC_SECRET is not configured"
	}
	return true, ""
}

func installEnabled(cfg corecfg.BackupRuntimeConfig) (bool, string) {
	if ok, reason := RuntimeEnabled(cfg); !ok {
		return false, reason
	}
	if strings.TrimSpace(cfg.AgentBinaryPath) == "" && strings.TrimSpace(cfg.AgentDownloadURL) == "" {
		return false, "neither POCKETCARGO_AGENT_BINARY_PATH nor POCKETCARGO_AGENT_DOWNLOAD_URL is configured"
	}
	return true, ""
}

func Install(ctx context.Context, host *domain.Host, cfg corecfg.BackupRuntimeConfig) error {
	if host != nil && host.RuntimeProfile != nil {
		return installContainer(ctx, host, cfg)
	}
	enabled, reason := installEnabled(cfg)
	if !enabled {
		return fmt.Errorf("%w: %s", ErrAgentRuntimeDisabled, reason)
	}
	if host == nil {
		return errors.New("host is required")
	}
	if err := validateManageableHost(host); err != nil {
		return err
	}

	rt := runtime{host: host}
	if err := installAgentBinary(ctx, rt, cfg); err != nil {
		return fmt.Errorf("install agent binary: %w", err)
	}
	if err := rt.writeFile(ctx, remoteConfigPath, renderGlobalConfig(host, cfg), 0o600); err != nil {
		return fmt.Errorf("write agent config: %w", err)
	}
	if err := rt.writeFile(ctx, remoteServicePath, []byte(renderSystemdUnit()), 0o644); err != nil {
		return fmt.Errorf("write agent service: %w", err)
	}
	if _, err := rt.runText(ctx,
		"sudo install -d -m 0755 "+shellQuote(filepath.Dir(remoteConfigPath))+" "+shellQuote(remoteInstanceDir)+" "+shellQuote(remoteStateDir)+
			" && sudo systemctl daemon-reload && sudo systemctl enable --now pocketcargo-agent.service"); err != nil {
		return fmt.Errorf("enable agent service: %w", err)
	}
	return nil
}

func installAgentBinary(ctx context.Context, rt runtime, cfg corecfg.BackupRuntimeConfig) error {
	binary, err := resolveAgentBinaryBytes(ctx, cfg)
	if err != nil {
		return err
	}
	if err := rt.writeFile(ctx, remoteBinaryPath, binary, 0o755); err != nil {
		return err
	}
	return nil
}

func resolveAgentBinaryBytes(ctx context.Context, cfg corecfg.BackupRuntimeConfig) ([]byte, error) {
	if path := strings.TrimSpace(cfg.AgentBinaryPath); path != "" {
		binary, err := os.ReadFile(path)
		if err == nil {
			return binary, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read local agent binary: %w", err)
		}
	}
	url := strings.TrimSpace(cfg.AgentDownloadURL)
	if url == "" {
		return nil, errors.New("agent binary is not available locally and no download url is configured")
	}
	cachePath := strings.TrimSpace(cfg.AgentCachePath)
	if cachePath != "" {
		if binary, err := os.ReadFile(cachePath); err == nil {
			return binary, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read cached agent binary: %w", err)
		}
	}
	return downloadAgentBinary(ctx, url, cachePath)
}

func downloadAgentBinary(ctx context.Context, url string, cachePath string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build agent download request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download agent binary: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("download agent binary failed: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	binary, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read downloaded agent binary: %w", err)
	}
	if cachePath != "" {
		if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
			return nil, fmt.Errorf("create agent cache dir: %w", err)
		}
		tempPath := cachePath + ".tmp"
		if err := os.WriteFile(tempPath, binary, 0o755); err != nil {
			return nil, fmt.Errorf("write agent cache: %w", err)
		}
		if err := os.Rename(tempPath, cachePath); err != nil {
			_ = os.Remove(tempPath)
			return nil, fmt.Errorf("move agent cache: %w", err)
		}
	}
	return binary, nil
}

// SyncHostConfig rewrites the host-level backup agent configuration from the
// current installation settings and reloads the running agent, without
// touching any instance. It is used to apply settings changes such as HMAC
// secret rotation or storage credential updates.
func SyncHostConfig(ctx context.Context, host *domain.Host, cfg corecfg.BackupRuntimeConfig) error {
	if host == nil {
		return errors.New("host is required")
	}
	if enabled, reason := RuntimeEnabled(cfg); !enabled {
		return fmt.Errorf("%w: %s", ErrAgentRuntimeDisabled, reason)
	}
	unlock := lockHostAgent(host.ID)
	defer unlock()
	if host.RuntimeProfile != nil {
		r, err := newContainerRuntime(host)
		if err != nil {
			return err
		}
		if err := r.requireAgent(ctx); err != nil {
			return err
		}
		revision := security.RandomString(24)
		payload, err := r.global(cfg, revision)
		if err != nil {
			return err
		}
		if err := r.writeConfig(ctx, r.configPath(), payload); err != nil {
			return fmt.Errorf("write agent config: %w", err)
		}
		if _, err := r.runner.Docker(ctx, "kill", "--signal", "HUP", r.name); err != nil {
			return fmt.Errorf("reload agent: %w", err)
		}
		return r.waitReady(ctx, revision)
	}
	if err := validateManageableHost(host); err != nil {
		return err
	}
	rt := runtime{host: host}
	if err := rt.writeFile(ctx, remoteConfigPath, renderGlobalConfig(host, cfg), 0o600); err != nil {
		return fmt.Errorf("write agent global config: %w", err)
	}
	if _, err := rt.runText(ctx, "sudo systemctl reload pocketcargo-agent.service"); err != nil {
		return fmt.Errorf("reload agent service: %w", err)
	}
	return nil
}

func SyncInstanceConfig(ctx context.Context, host *domain.Host, instance *domain.Instance, cfg corecfg.BackupRuntimeConfig) error {
	if host != nil && host.RuntimeProfile != nil && instance != nil {
		return syncContainerConfig(ctx, host, instance, cfg)
	}
	if host == nil || instance == nil {
		return errors.New("host and instance are required")
	}
	if err := validateManageableHost(host); err != nil {
		return err
	}
	enabled, reason := RuntimeEnabled(cfg)
	if !enabled {
		return fmt.Errorf("%w: %s", ErrAgentRuntimeDisabled, reason)
	}

	rt := runtime{host: host}
	if err := rt.writeFile(ctx, remoteConfigPath, renderGlobalConfig(host, cfg), 0o600); err != nil {
		return fmt.Errorf("write agent global config: %w", err)
	}
	payload, err := json.MarshalIndent(buildInstanceConfig(instance, cfg), "", "  ")
	if err != nil {
		return fmt.Errorf("marshal instance config: %w", err)
	}
	target := filepath.Join(remoteInstanceDir, strings.TrimSpace(instance.ID)+".json")
	if err := rt.writeFile(ctx, target, append(payload, '\n'), 0o600); err != nil {
		return fmt.Errorf("write instance config: %w", err)
	}
	if _, err := rt.runText(ctx, "sudo systemctl reload pocketcargo-agent.service"); err != nil {
		return fmt.Errorf("reload agent service: %w", err)
	}
	return nil
}

func RemoveInstanceConfig(ctx context.Context, host *domain.Host, instanceID string) error {
	if host != nil && host.RuntimeProfile != nil {
		return removeContainerConfig(ctx, host, instanceID)
	}
	if host == nil || strings.TrimSpace(instanceID) == "" {
		return nil
	}
	if err := validateManageableHost(host); err != nil {
		return err
	}
	rt := runtime{host: host}
	target := filepath.Join(remoteInstanceDir, strings.TrimSpace(instanceID)+".json")
	if _, err := rt.runText(ctx, "sudo rm -f "+shellQuote(target)+" && (sudo systemctl reload pocketcargo-agent.service || true)"); err != nil {
		return err
	}
	return nil
}

func RunDailyFullOnce(ctx context.Context, host *domain.Host, instanceID string, requests ...agentcfg.BackupRequest) error {
	var request agentcfg.BackupRequest
	if len(requests) > 0 {
		request = requests[0]
	}
	args, err := request.Args()
	if err != nil {
		return err
	}
	if host != nil && host.RuntimeProfile != nil {
		return dailyFullContainer(ctx, host, instanceID, args)
	}
	if host == nil {
		return errors.New("host is required")
	}
	if err := validateManageableHost(host); err != nil {
		return err
	}
	if strings.TrimSpace(instanceID) == "" {
		return errors.New("instance id is required")
	}
	rt := runtime{host: host}
	command := "sudo " + shellQuote(remoteBinaryPath) + " -config " + shellQuote(remoteConfigPath) + " -run-daily-full-once " + shellQuote(instanceID)
	for _, arg := range args {
		command += " " + shellQuote(arg)
	}
	_, err = rt.runText(ctx, command)
	return err
}

func buildInstanceConfig(instance *domain.Instance, cfg corecfg.BackupRuntimeConfig) map[string]any {
	paths := instanceruntime.ForPointers(instance.ID, instance.CurrentVersionID, instance.CurrentGeneration, instance.CurrentStorageSnapshot)
	backupMode := strings.TrimSpace(strings.ToLower(instance.BackupMode))
	if backupMode == "" {
		backupMode = "daily_full"
	}
	objectPrefix := buildInstanceObjectPrefix(cfg.Storage.ObjectPrefix, instance.ID, instance.CurrentGeneration)
	litestreamEnabled := backupMode == "streaming"

	return map[string]any{
		"instance_id":                instance.ID,
		"backup_mode":                backupMode,
		"db_generation_id":           strings.TrimSpace(instance.CurrentGeneration),
		"db_generation_no":           generationNo(instance.CurrentGeneration),
		"runtime_user":               "",
		"db_path":                    paths.DBPath,
		"full_backup_cron":           "@daily",
		"daily_full_retention_count": dailyFullRetentionCount(),
		"runtime_paths": map[string]any{
			"hooks_dir":      paths.HooksDir,
			"migrations_dir": paths.MigrationsDir,
			"data_dir":       paths.DataDir,
			"storage_dir":    paths.StorageDir,
		},
		"storage": map[string]any{
			"provider":         storageProviderOrDefault(cfg.Storage.Provider),
			"bucket":           strings.TrimSpace(cfg.Storage.Bucket),
			"object_prefix":    objectPrefix,
			"endpoint":         strings.TrimSpace(cfg.Storage.Endpoint),
			"region":           strings.TrimSpace(cfg.Storage.Region),
			"access_key":       strings.TrimSpace(cfg.Storage.AccessKey),
			"secret_key":       strings.TrimSpace(cfg.Storage.SecretKey),
			"force_path_style": cfg.Storage.ForcePathStyle,
		},
		"litestream": map[string]any{
			"enabled":                     litestreamEnabled,
			"sync_interval":               "5s",
			"l0_retention":                "24h",
			"l0_retention_check_interval": "1h",
			"level_1_interval":            "24h",
			"level_2_interval":            "168h",
			"level_3_interval":            "720h",
			"snapshot_interval":           "24h",
			"snapshot_retention":          "168h",
		},
	}
}

func renderGlobalConfig(host *domain.Host, cfg corecfg.BackupRuntimeConfig) []byte {
	storage := cfg.Storage
	doc := map[string]any{
		"admin_url":           cfg.AdminURL,
		"worker_id":           "backup-agent-" + strings.TrimSpace(host.ID),
		"hmac_secret":         cfg.HMACSecret,
		"heartbeat_interval":  "30s",
		"instance_config_dir": remoteInstanceDir,
		"state_dir":           remoteStateDir,
		"storage": map[string]any{
			"provider":         storageProviderOrDefault(storage.Provider),
			"bucket":           strings.TrimSpace(storage.Bucket),
			"object_prefix":    strings.Trim(strings.TrimSpace(storage.ObjectPrefix), "/"),
			"endpoint":         strings.TrimSpace(storage.Endpoint),
			"region":           strings.TrimSpace(storage.Region),
			"access_key":       strings.TrimSpace(storage.AccessKey),
			"secret_key":       strings.TrimSpace(storage.SecretKey),
			"force_path_style": storage.ForcePathStyle,
		},
		"meta": map[string]string{
			"managed_by": "pocketcargo-core",
			"host_id":    strings.TrimSpace(host.ID),
		},
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	return append(raw, '\n')
}

func renderLitestreamEnv(storage corecfg.BackupStorageConfig) string {
	envs := []string{}
	if value := strings.TrimSpace(storage.AccessKey); value != "" {
		envs = append(envs, "AWS_ACCESS_KEY_ID="+shellQuote(value))
	}
	if value := strings.TrimSpace(storage.SecretKey); value != "" {
		envs = append(envs, "AWS_SECRET_ACCESS_KEY="+shellQuote(value))
	}
	if value := strings.TrimSpace(storage.Region); value != "" {
		envs = append(envs, "AWS_DEFAULT_REGION="+shellQuote(value))
	}
	return strings.Join(envs, " ")
}

func renderSystemdUnit() string {
	return `[Unit]
Description=PocketCargo Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/pocketcargo-agent -config /etc/pocketcargo/backup-agent/config.json
ExecReload=/bin/kill -HUP $MAINPID
Restart=always
RestartSec=5
User=root
Group=root
WorkingDirectory=/

[Install]
WantedBy=multi-user.target
`
}

func buildInstanceObjectPrefix(basePrefix string, instanceID string, generationID string) string {
	parts := make([]string, 0, 4)
	if value := strings.Trim(strings.TrimSpace(basePrefix), "/"); value != "" {
		parts = append(parts, value)
	}
	parts = append(parts, "instances", strings.TrimSpace(instanceID))
	if value := strings.Trim(strings.TrimSpace(generationID), "/"); value != "" {
		parts = append(parts, value)
	}
	return strings.Join(parts, "/")
}

func BuildReplicaURL(storage corecfg.BackupStorageConfig, objectPrefix string) string {
	base := "s3://" + strings.TrimSpace(storage.Bucket) + "/" + strings.Trim(strings.TrimSpace(objectPrefix), "/")
	query := url.Values{}
	if endpoint := strings.TrimSpace(storage.Endpoint); endpoint != "" {
		query.Set("endpoint", endpoint)
	}
	if raw := query.Encode(); raw != "" {
		return base + "?" + raw
	}
	return base
}

func sudoPrefix(host *domain.Host) string {
	if host != nil && host.AccessMode == domain.AccessModeLocal && strings.TrimSpace(os.Getenv("POCKETCARGO_LOCAL_NO_SUDO")) == "1" {
		return ""
	}
	return "sudo "
}

func generationNo(generationID string) int {
	if strings.TrimSpace(generationID) == "" {
		return 0
	}
	return 1
}

func dailyFullRetentionCount() int {
	value := settings.Int(settings.KeyBackupDailyRetentionCount)
	if value <= 0 {
		return defaultDailyRetain
	}
	return value
}

func storageProviderOrDefault(value string) string {
	if strings.TrimSpace(value) == "" {
		return "s3"
	}
	return strings.TrimSpace(value)
}

func validateManageableHost(host *domain.Host) error {
	if host == nil {
		return errors.New("host is required")
	}
	if host.RuntimeProfile != nil {
		return hostruntime.ErrRuntimeNotIntegrated
	}
	switch host.AccessMode {
	case domain.AccessModeLocal:
		return nil
	case domain.AccessModeSSH:
		if strings.TrimSpace(host.IP) == "" {
			return fmt.Errorf("%w: host ip is missing", ErrAgentHostUnmanageable)
		}
		if strings.TrimSpace(host.SSHKey) == "" {
			return fmt.Errorf("%w: host ssh key is missing", ErrAgentHostUnmanageable)
		}
		if _, err := ssh.ParsePrivateKey([]byte(strings.TrimSpace(host.SSHKey))); err != nil {
			return fmt.Errorf("%w: invalid host ssh private key", ErrAgentHostUnmanageable)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported access mode %s", ErrAgentHostUnmanageable, host.AccessMode)
	}
}

func (r runtime) runText(ctx context.Context, command string) (string, error) {
	data, err := r.runBytes(ctx, command)
	return strings.TrimSpace(string(data)), err
}

func (r runtime) runWithStdin(ctx context.Context, command string, stdin []byte) error {
	switch r.host.AccessMode {
	case domain.AccessModeLocal:
		_, err := runLocalCommand(ctx, command, stdin)
		return err
	case domain.AccessModeSSH:
		req, err := buildSSHRequest(r.host, command, stdin)
		if err != nil {
			return err
		}
		_, err = runSSHCommand(ctx, req)
		return err
	default:
		return fmt.Errorf("unsupported host access mode: %s", r.host.AccessMode)
	}
}

func (r runtime) runBytes(ctx context.Context, command string) ([]byte, error) {
	switch r.host.AccessMode {
	case domain.AccessModeLocal:
		return runLocalCommand(ctx, command, nil)
	case domain.AccessModeSSH:
		req, err := buildSSHRequest(r.host, command, nil)
		if err != nil {
			return nil, err
		}
		return runSSHCommand(ctx, req)
	default:
		return nil, fmt.Errorf("unsupported host access mode: %s", r.host.AccessMode)
	}
}

func (r runtime) writeFile(ctx context.Context, target string, content []byte, mode os.FileMode) error {
	switch r.host.AccessMode {
	case domain.AccessModeLocal:
		temp, err := os.CreateTemp("", "pocketcargo-agent-*")
		if err != nil {
			return err
		}
		tempPath := temp.Name()
		if _, err := temp.Write(content); err != nil {
			_ = temp.Close()
			_ = os.Remove(tempPath)
			return err
		}
		if err := temp.Close(); err != nil {
			_ = os.Remove(tempPath)
			return err
		}
		defer os.Remove(tempPath)

		command := "sudo install -d -m 0755 " + shellQuote(filepath.Dir(target)) +
			" && sudo cp " + shellQuote(tempPath) + " " + shellQuote(target) +
			" && sudo chmod " + shellQuote(fmt.Sprintf("%04o", mode)) + " " + shellQuote(target)
		_, err = r.runText(ctx, command)
		return err
	case domain.AccessModeSSH:
		req, err := buildSSHRequest(r.host, "sudo install -d -m 0755 "+shellQuote(filepath.Dir(target))+" && sudo /bin/sh -lc 'cat > "+shellQuote(target)+"' && sudo chmod "+fmt.Sprintf("%04o", mode)+" "+shellQuote(target), content)
		if err != nil {
			return err
		}
		return writeSSHFile(ctx, req)
	default:
		return fmt.Errorf("unsupported host access mode: %s", r.host.AccessMode)
	}
}

func buildSSHRequest(host *domain.Host, command string, stdin []byte) (sshCommandRequest, error) {
	user := strings.TrimSpace(host.SSHUser)
	if user == "" {
		user = defaultSSHUser
	}
	port := host.SSHPort
	if port <= 0 {
		port = defaultSSHPort
	}
	key := strings.TrimSpace(host.SSHKey)
	if key == "" {
		return sshCommandRequest{}, errors.New("host ssh key is missing")
	}
	signer, err := ssh.ParsePrivateKey([]byte(key))
	if err != nil {
		return sshCommandRequest{}, fmt.Errorf("parse host ssh key: %w", err)
	}
	return sshCommandRequest{
		Endpoint:        net.JoinHostPort(strings.TrimSpace(host.IP), strconv.Itoa(port)),
		User:            user,
		Command:         command,
		AuthMethod:      ssh.PublicKeys(signer),
		HostKeyCallback: sshkeys.TOFUCallback(strings.TrimSpace(host.SSHKeyFingerprint), nil),
		ConnectTimeout:  defaultConnectWait,
		CommandTimeout:  defaultCommandWait,
		Stdin:           stdin,
	}, nil
}

func runLocalCommand(ctx context.Context, command string, stdin []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "bash", "-lc", command)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		combined := bytes.TrimSpace(append(stdout.Bytes(), stderr.Bytes()...))
		if len(combined) == 0 {
			return nil, err
		}
		return combined, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(combined)))
	}
	return stdout.Bytes(), nil
}

func shellJoin(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, shellQuote(part))
	}
	return strings.Join(out, " ")
}

func writeSSHFile(ctx context.Context, req sshCommandRequest) error {
	_, err := runSSHCommand(ctx, req)
	return err
}

func runSSHCommand(ctx context.Context, req sshCommandRequest) ([]byte, error) {
	if req.Endpoint == "" {
		return nil, errors.New("missing ssh endpoint")
	}
	if req.User == "" {
		return nil, errors.New("missing ssh user")
	}
	if req.AuthMethod == nil {
		return nil, errors.New("missing ssh auth method")
	}
	if req.HostKeyCallback == nil {
		return nil, errors.New("missing ssh host key callback (use sshkeys.TOFUCallback)")
	}

	dialer := net.Dialer{Timeout: req.ConnectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", req.Endpoint)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	clientConfig := &ssh.ClientConfig{
		User:            req.User,
		Auth:            []ssh.AuthMethod{req.AuthMethod},
		HostKeyCallback: req.HostKeyCallback,
		Timeout:         req.ConnectTimeout,
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, req.Endpoint, clientConfig)
	if err != nil {
		return nil, err
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()

	if len(req.Stdin) > 0 {
		stdin, err := session.StdinPipe()
		if err != nil {
			return nil, err
		}
		go func() {
			_, _ = io.Copy(stdin, bytes.NewReader(req.Stdin))
			_ = stdin.Close()
		}()
	}

	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, runErr := session.CombinedOutput(req.Command)
		done <- result{out: out, err: runErr}
	}()

	timer := time.NewTimer(req.CommandTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		_ = client.Close()
		return nil, ctx.Err()
	case <-timer.C:
		_ = client.Close()
		return nil, fmt.Errorf("ssh command timeout after %s", req.CommandTimeout)
	case result := <-done:
		if result.err != nil {
			message := strings.TrimSpace(string(result.out))
			if message == "" {
				return nil, result.err
			}
			return nil, fmt.Errorf("%w: %s", result.err, message)
		}
		return result.out, nil
	}
}

func shellQuote(value string) string {
	return shellescape.Quote(value)
}
