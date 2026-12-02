package hostruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"golang.org/x/crypto/ssh"
)

type Command struct {
	Program string
	Args    []string
	Stdin   io.Reader
	Timeout time.Duration
}

type Result struct{ Stdout, Stderr []byte }
type Runner struct {
	host          *domain.Host
	fingerprintMu sync.Mutex
	fingerprint   string
}

func New(host *domain.Host) (*Runner, error) {
	if host == nil {
		return nil, errors.New("host is required")
	}
	if host.AccessMode != domain.AccessModeLocal && host.AccessMode != domain.AccessModeSSH {
		return nil, errors.New("unsupported host transport")
	}
	if host.RuntimeProfile != nil {
		if err := Validate(host.RuntimeProfile); err != nil {
			return nil, err
		}
		if host.AccessMode == domain.AccessModeLocal && os.Geteuid() != host.RuntimeProfile.OwnerUID {
			return nil, errors.New("local process UID differs from runtime owner; use that account or SSH access")
		}
		if host.AccessMode == domain.AccessModeSSH && host.SSHUser != host.RuntimeProfile.OwnerUser {
			return nil, errors.New("SSH account differs from runtime owner")
		}
	}
	copyHost := *host
	if host.RuntimeProfile != nil {
		copyProfile := *host.RuntimeProfile
		copyHost.RuntimeProfile = &copyProfile
	}
	return &Runner{host: &copyHost, fingerprint: copyHost.SSHKeyFingerprint}, nil
}

// Fingerprint returns the verified or first observed SSH host identity.
func (r *Runner) Fingerprint() string {
	r.fingerprintMu.Lock()
	defer r.fingerprintMu.Unlock()
	return r.fingerprint
}

func (r *Runner) Run(ctx context.Context, command Command) (Result, error) {
	if command.Program == "" || strings.ContainsRune(command.Program, 0) {
		return Result{}, errors.New("command program is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := command.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if r.host.AccessMode == domain.AccessModeLocal {
		cmd := exec.CommandContext(ctx, command.Program, command.Args...)
		cmd.Stdin = command.Stdin
		cmd.Env = r.environment()
		var out, diagnostics bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &diagnostics
		err := cmd.Run()
		result := Result{out.Bytes(), diagnostics.Bytes()}
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			return result, errors.New("local host command failed")
		}
		return result, nil
	}
	return r.runSSH(ctx, command)
}

func (r *Runner) Shell(ctx context.Context, script string, stdin io.Reader) (Result, error) {
	if IsRootless(r.host) {
		p := r.host.RuntimeProfile
		// Transitional adapter for existing trusted scripts. Every docker call
		// routes to the same endpoint; no login-shell or default-context lookup.
		script = "docker() { command " + shellescape.Quote(p.DockerBinary) + " --host " + shellescape.Quote("unix://"+p.DockerSocket) + " \"$@\"; };\n" + script
	}
	return r.Run(ctx, Command{Program: "/bin/sh", Args: []string{"-c", script}, Stdin: stdin})
}

func (r *Runner) Docker(ctx context.Context, args ...string) (Result, error) {
	if !IsRootless(r.host) {
		return Result{}, errors.New("explicit Docker operation requires a rootless profile")
	}
	p := r.host.RuntimeProfile
	return r.Run(ctx, Command{Program: p.DockerBinary, Args: append([]string{"--host", "unix://" + p.DockerSocket}, args...)})
}

func (r *Runner) environment() []string {
	if !IsRootless(r.host) {
		return os.Environ()
	}
	p := r.host.RuntimeProfile
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "HOME", "PATH", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_CONFIG":
			continue
		}
		env = append(env, entry)
	}
	return append(env, "HOME="+p.HomeDir, "PATH="+p.HomeDir+"/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "XDG_RUNTIME_DIR="+p.RuntimeDir, "DBUS_SESSION_BUS_ADDRESS=unix:path="+p.RuntimeDir+"/bus")
}

func (r *Runner) runSSH(ctx context.Context, command Command) (Result, error) {
	host := r.host
	if host.IP == "" || host.SSHUser == "" || host.SSHKey == "" {
		return Result{}, errors.New("SSH host requires address, account and private key")
	}
	signer, err := ssh.ParsePrivateKey([]byte(host.SSHKey))
	if err != nil {
		return Result{}, errors.New("invalid SSH private key")
	}
	port := host.SSHPort
	if port <= 0 {
		port = 22
	}
	endpoint := net.JoinHostPort(host.IP, strconv.Itoa(port))
	connection, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", endpoint)
	if err != nil {
		return Result{}, fmt.Errorf("connect SSH host: %w", err)
	}
	defer connection.Close()
	stopConnection := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopConnection()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	}
	clientConfig := &ssh.ClientConfig{User: host.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: sshkeys.TOFUCallback(r.Fingerprint(), func(fp string) error {
		r.fingerprintMu.Lock()
		defer r.fingerprintMu.Unlock()
		if r.fingerprint != "" && r.fingerprint != fp {
			return errors.New("concurrent SSH host identity mismatch")
		}
		r.fingerprint = fp
		return nil
	})}
	clientConn, chans, reqs, err := ssh.NewClientConn(connection, endpoint, clientConfig)
	if err != nil {
		return Result{}, errors.New("SSH handshake or host identity verification failed")
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	session, err := client.NewSession()
	if err != nil {
		return Result{}, errors.New("open SSH session failed")
	}
	defer session.Close()
	var out, diagnostics bytes.Buffer
	session.Stdout = &out
	session.Stderr = &diagnostics
	session.Stdin = command.Stdin
	parts := []string{shellescape.Quote(command.Program)}
	for _, arg := range command.Args {
		parts = append(parts, shellescape.Quote(arg))
	}
	encoded := strings.Join(parts, " ")
	if IsRootless(host) {
		p := host.RuntimeProfile
		encoded = "env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG " + shellescape.Quote("HOME="+p.HomeDir) + " " + shellescape.Quote("PATH="+p.HomeDir+"/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin") + " " + shellescape.Quote("XDG_RUNTIME_DIR="+p.RuntimeDir) + " " + shellescape.Quote("DBUS_SESSION_BUS_ADDRESS=unix:path="+p.RuntimeDir+"/bus") + " " + encoded
	}
	err = session.Run(encoded)
	result := Result{out.Bytes(), diagnostics.Bytes()}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil {
		return result, errors.New("SSH host command failed")
	}
	return result, nil
}
