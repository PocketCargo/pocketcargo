package hostexec

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"golang.org/x/crypto/ssh"
)

const (
	defaultOpsUser               = "pcops"
	defaultLitestreamVersion     = "0.5.8"
	defaultSSHConnectTimeoutSec  = 10
	defaultSSHReadyTimeoutSec    = 180
	defaultSSHReadyIntervalSec   = 5
	defaultSSHCommandTimeoutSec  = 1200
	defaultBootstrapScriptPath   = ""
	envVMInitOpsUser             = "POCKETCARGO_VM_INIT_OPS_USER"
	envVMInitScriptPath          = "POCKETCARGO_VM_INIT_SCRIPT_PATH"
	envLitestreamVersion         = "POCKETCARGO_LITESTREAM_VERSION"
	envSSHConnectTimeoutSec      = "POCKETCARGO_SSH_CONNECT_TIMEOUT_SEC"
	envSSHBootstrapTimeoutSec    = "POCKETCARGO_SSH_BOOTSTRAP_TIMEOUT_SEC"
	envSSHBootstrapRetryInterval = "POCKETCARGO_SSH_BOOTSTRAP_RETRY_INTERVAL_SEC"
	envSSHCommandTimeoutSec      = "POCKETCARGO_SSH_COMMAND_TIMEOUT_SEC"
)

var opsUserPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

//go:embed scripts/init_vm_ubuntu.sh
var embeddedBootstrapScript string

type BootstrapMode string

const (
	BootstrapModeLocal BootstrapMode = "local"
	BootstrapModeSSH   BootstrapMode = "ssh"
)

type BootstrapScriptOptions struct {
	Mode              BootstrapMode
	ScriptBody        string
	OpsUser           string
	OpsPublicKey      string
	OpsPassword       string
	LitestreamVersion string
	ConfigureSSH      bool
}

type SSHBootstrapConfig struct {
	ConnectTimeout time.Duration
	ReadyTimeout   time.Duration
	ReadyInterval  time.Duration
	CommandTimeout time.Duration
}

func ResolveOpsUser() (string, error) {
	opsUser := strings.TrimSpace(envOrDefault(envVMInitOpsUser, defaultOpsUser))
	if !opsUserPattern.MatchString(opsUser) {
		return "", fmt.Errorf("invalid ops user %q", opsUser)
	}
	return opsUser, nil
}

func ResolveLitestreamVersion() string {
	return strings.TrimSpace(envOrDefault(envLitestreamVersion, defaultLitestreamVersion))
}

func ResolveBootstrapScript() (string, error) {
	overridePath := strings.TrimSpace(envOrDefault(envVMInitScriptPath, defaultBootstrapScriptPath))
	if overridePath != "" {
		content, err := os.ReadFile(overridePath)
		if err != nil {
			return "", fmt.Errorf("read bootstrap script override: %w", err)
		}
		script := strings.TrimSpace(string(content))
		if script == "" {
			return "", errors.New("bootstrap script override is empty")
		}
		return script + "\n", nil
	}

	script := strings.TrimSpace(embeddedBootstrapScript)
	if script == "" {
		return "", errors.New("embedded bootstrap script is empty")
	}
	return script + "\n", nil
}

func ResolveSSHBootstrapConfig() SSHBootstrapConfig {
	return SSHBootstrapConfig{
		ConnectTimeout: time.Duration(envIntOrDefault(envSSHConnectTimeoutSec, defaultSSHConnectTimeoutSec)) * time.Second,
		ReadyTimeout:   time.Duration(envIntOrDefault(envSSHBootstrapTimeoutSec, defaultSSHReadyTimeoutSec)) * time.Second,
		ReadyInterval:  time.Duration(envIntOrDefault(envSSHBootstrapRetryInterval, defaultSSHReadyIntervalSec)) * time.Second,
		CommandTimeout: time.Duration(envIntOrDefault(envSSHCommandTimeoutSec, defaultSSHCommandTimeoutSec)) * time.Second,
	}
}

func BuildBootstrapBashScript(opts BootstrapScriptOptions) (string, error) {
	if opts.Mode != BootstrapModeLocal && opts.Mode != BootstrapModeSSH {
		return "", fmt.Errorf("invalid bootstrap mode %q", opts.Mode)
	}
	if !opsUserPattern.MatchString(opts.OpsUser) {
		return "", fmt.Errorf("invalid ops user %q", opts.OpsUser)
	}

	script := strings.TrimSpace(opts.ScriptBody)
	if script == "" {
		return "", errors.New("bootstrap script is empty")
	}

	publicKey := strings.TrimSpace(opts.OpsPublicKey)
	if publicKey == "" {
		return "", errors.New("ops public key is required")
	}
	opsPassword := strings.TrimSpace(opts.OpsPassword)
	if opsPassword == "" {
		return "", errors.New("ops password is required")
	}
	publicKeyB64 := base64.StdEncoding.EncodeToString([]byte(publicKey))
	passwordB64 := base64.StdEncoding.EncodeToString([]byte(opsPassword))
	scriptB64 := base64.StdEncoding.EncodeToString([]byte(script + "\n"))

	litestreamVersion := strings.TrimSpace(opts.LitestreamVersion)
	if litestreamVersion == "" {
		litestreamVersion = defaultLitestreamVersion
	}

	lines := []string{
		"set -euo pipefail",
		"umask 077",
		"cat <<'PC_SCRIPT_EOF' | base64 -d >/tmp/pocketcargo-init-vm.sh",
		scriptB64,
		"PC_SCRIPT_EOF",
		"chmod 700 /tmp/pocketcargo-init-vm.sh",
		fmt.Sprintf(
			"POCKETCARGO_BOOTSTRAP_MODE=%s CONFIGURE_SSH=%s LITESTREAM_VERSION=%s OPS_USER=%s OPS_PUBKEY_B64=%s OPS_PASSWORD_B64=%s /tmp/pocketcargo-init-vm.sh",
			shellQuote(string(opts.Mode)),
			shellQuote(boolToString(opts.ConfigureSSH)),
			shellQuote(litestreamVersion),
			shellQuote(opts.OpsUser),
			shellQuote(publicKeyB64),
			shellQuote(passwordB64),
		),
		"rm -f /tmp/pocketcargo-init-vm.sh",
	}

	return strings.Join(lines, "\n"), nil
}

func GenerateOpsPassword() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	const bodyLen = 18

	buf := make([]byte, bodyLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ops password: %w", err)
	}

	var out strings.Builder
	out.WriteString("PcOps-")
	for _, b := range buf {
		out.WriteByte(alphabet[int(b)%len(alphabet)])
	}
	return out.String(), nil
}

func WrapBashCommand(script string) string {
	return "bash -lc " + shellQuote(script)
}

func GenerateSSHKeyPair() (privatePEM string, authorizedPublicKey string, err error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", fmt.Errorf("generate ssh key: %w", err)
	}

	privateBlock := &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	}
	privateBytes := pem.EncodeToMemory(privateBlock)

	publicKey, err := ssh.NewPublicKey(&privateKey.PublicKey)
	if err != nil {
		return "", "", fmt.Errorf("marshal ssh public key: %w", err)
	}

	return string(privateBytes), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(publicKey))), nil
}

func AuthorizedPublicKeyFromPrivate(privatePEM string) (string, error) {
	signer, err := ssh.ParsePrivateKey([]byte(privatePEM))
	if err != nil {
		return "", fmt.Errorf("parse private key: %w", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

func envOrDefault(key string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func envIntOrDefault(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func shellQuote(raw string) string {
	return shellescape.Quote(raw)
}

func boolToString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func ShortOutput(output string) string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return ""
	}

	const maxLen = 500
	if len(trimmed) <= maxLen {
		return trimmed
	}
	return trimmed[:maxLen] + "..."
}

func FormatBootstrapError(base error, output string) string {
	if base == nil {
		return ""
	}

	short := ShortOutput(output)
	if short == "" {
		return base.Error()
	}
	return base.Error() + ": " + short
}
