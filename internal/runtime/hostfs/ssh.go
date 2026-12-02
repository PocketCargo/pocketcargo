package hostfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"golang.org/x/crypto/ssh"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
)

const (
	sshConnectTimeout = 15 * time.Second
	sshIOTimeout      = 5 * time.Minute
	defaultSSHPort    = 22
)

type sshOperator struct {
	host *domain.Host
}

func (s sshOperator) WriteFile(ctx context.Context, path string, content []byte, mode os.FileMode) error {
	if path == "" {
		return fmt.Errorf("hostfs: path is required")
	}
	if mode == 0 {
		mode = 0o644
	}
	// Two-step: mkdir parent, then stream content via stdin into the target
	// path. The bootstrap (init_vm_ubuntu.sh) chowns /opt/pocketcargo/instances
	// to the ops user, so we don't need sudo here — and using sudo would
	// leave root-owned dirs that block later non-sudo writes (e.g. the
	// instanceexec runtime mkdir -p for docker bind-mount paths).
	parent := filepath.Dir(path)
	mkdirCmd := fmt.Sprintf("mkdir -p %s", shellescape.Quote(parent))
	if err := s.runCommand(ctx, mkdirCmd, nil); err != nil {
		return fmt.Errorf("hostfs ssh mkdir %s: %w", parent, err)
	}

	// `dd of=...` reads from stdin; we then chmod to the requested mode.
	writeCmd := fmt.Sprintf(
		"dd of=%s status=none && chmod %o %s",
		shellescape.Quote(path),
		mode.Perm(),
		shellescape.Quote(path),
	)
	if err := s.runCommand(ctx, writeCmd, bytes.NewReader(content)); err != nil {
		return fmt.Errorf("hostfs ssh write %s: %w", path, err)
	}
	return nil
}

func (s sshOperator) RunCommand(ctx context.Context, command string) error {
	if command == "" {
		return nil
	}
	return s.runCommand(ctx, command, nil)
}

func (s sshOperator) runCommand(ctx context.Context, command string, stdin *bytes.Reader) error {
	_, err := s.output(ctx, command, stdin)
	return err
}

func (s sshOperator) output(ctx context.Context, command string, stdin *bytes.Reader) (string, error) {
	if s.host == nil {
		return "", ErrMissingHost
	}
	ip := strings.TrimSpace(s.host.IP)
	user := strings.TrimSpace(s.host.SSHUser)
	keyPEM := strings.TrimSpace(s.host.SSHKey)
	if ip == "" || user == "" || keyPEM == "" {
		return "", errors.New("hostfs ssh: host missing ip / ssh_user / ssh_key")
	}
	port := s.host.SSHPort
	if port == 0 {
		port = defaultSSHPort
	}

	signer, err := ssh.ParsePrivateKey([]byte(keyPEM))
	if err != nil {
		return "", fmt.Errorf("hostfs ssh: parse private key: %w", err)
	}
	fingerprint := strings.TrimSpace(s.host.SSHKeyFingerprint)
	clientConfig := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: sshkeys.TOFUCallback(fingerprint, nil),
		Timeout:         sshConnectTimeout,
	}

	endpoint := net.JoinHostPort(ip, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: sshConnectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", endpoint)
	if err != nil {
		return "", fmt.Errorf("hostfs ssh dial %s: %w", endpoint, err)
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, endpoint, clientConfig)
	if err != nil {
		_ = conn.Close()
		return "", fmt.Errorf("hostfs ssh handshake: %w", err)
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("hostfs ssh new session: %w", err)
	}
	defer session.Close()

	if stdin != nil {
		session.Stdin = stdin
	}

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	done := make(chan error, 1)
	go func() {
		done <- session.Run(command)
	}()

	timer := time.NewTimer(sshIOTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		_ = client.Close()
		return "", ctx.Err()
	case <-timer.C:
		_ = client.Close()
		return "", fmt.Errorf("hostfs ssh timeout after %s", sshIOTimeout)
	case err := <-done:
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return stdout.String(), nil
	}
}
