package sshexec

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"golang.org/x/crypto/ssh"
)

var (
	ErrMissingSSHHost       = errors.New("ssh bootstrap requires host ip")
	ErrMissingSSHAuth       = errors.New("ssh bootstrap requires ssh_key or password")
	ErrAmbiguousSSHAuth     = errors.New("ssh bootstrap accepts either ssh_key or password")
	ErrInvalidSSHPrivateKey = errors.New("invalid ssh private key")
)

type Executor struct {
	run func(context.Context, sshCommandRequest) (string, error)
}

type sshCommandRequest struct {
	Endpoint        string
	User            string
	Command         string
	AuthMethod      ssh.AuthMethod
	HostKeyCallback ssh.HostKeyCallback
	ConnectTimeout  time.Duration
	CommandTimeout  time.Duration
}

func New() hostexec.Executor {
	return &Executor{
		run: runSSHCommand,
	}
}

func (e *Executor) Bootstrap(ctx context.Context, input hostexec.BootstrapInput) (hostexec.BootstrapResult, error) {
	ip := strings.TrimSpace(input.IP)
	if ip == "" {
		return hostexec.BootstrapResult{}, ErrMissingSSHHost
	}

	sshUser := strings.TrimSpace(input.SSHUser)
	if sshUser == "" {
		sshUser = "root"
	}

	sshPort := input.SSHPort
	if sshPort <= 0 {
		sshPort = 22
	}

	initialAuth, privateKey, publicKey, authMode, err := resolveInitialSSHAuth(input.SSHKey, input.Password)
	if err != nil {
		return hostexec.BootstrapResult{}, err
	}

	opsUser, err := hostexec.ResolveOpsUser()
	if err != nil {
		return hostexec.BootstrapResult{}, err
	}
	opsPassword, err := hostexec.GenerateOpsPassword()
	if err != nil {
		return hostexec.BootstrapResult{}, err
	}

	script, err := hostexec.ResolveBootstrapScript()
	if err != nil {
		return hostexec.BootstrapResult{}, err
	}

	bashScript, err := hostexec.BuildBootstrapBashScript(hostexec.BootstrapScriptOptions{
		Mode:              hostexec.BootstrapModeSSH,
		ScriptBody:        script,
		OpsUser:           opsUser,
		OpsPublicKey:      publicKey,
		OpsPassword:       opsPassword,
		LitestreamVersion: hostexec.ResolveLitestreamVersion(),
		ConfigureSSH:      input.ConfigureSSH,
	})
	if err != nil {
		return hostexec.BootstrapResult{}, err
	}

	settings := hostexec.ResolveSSHBootstrapConfig()
	runner := e.run
	if runner == nil {
		runner = runSSHCommand
	}

	endpoint := net.JoinHostPort(ip, strconv.Itoa(sshPort))

	var capturedFP string
	recordFP := sshkeys.TOFUCallback("", func(fp string) error {
		capturedFP = fp
		return nil
	})

	activeUser := sshUser
	if err := waitSSHReady(ctx, runner, endpoint, activeUser, initialAuth, recordFP, settings); err != nil {
		if authMode == "key" && activeUser != opsUser {
			if fallbackErr := waitSSHReady(ctx, runner, endpoint, opsUser, initialAuth, recordFP, settings); fallbackErr == nil {
				activeUser = opsUser
				if _, dockerErr := runner(ctx, sshCommandRequest{
					Endpoint:        endpoint,
					User:            opsUser,
					Command:         "docker --version",
					AuthMethod:      initialAuth,
					HostKeyCallback: recordFP,
					ConnectTimeout:  settings.ConnectTimeout,
					CommandTimeout:  settings.ConnectTimeout,
				}); dockerErr == nil {
					return hostexec.BootstrapResult{
						PublicIP:          ip,
						EffectiveUser:     opsUser,
						EffectivePort:     sshPort,
						GeneratedSSHKey:   privateKey,
						GeneratedPassword: opsPassword,
						SSHKeyFingerprint: capturedFP,
					}, nil
				}
			}
		}

		return hostexec.BootstrapResult{}, err
	}

	output, err := runner(ctx, sshCommandRequest{
		Endpoint:        endpoint,
		User:            activeUser,
		Command:         hostexec.WrapBashCommand(bashScript),
		AuthMethod:      initialAuth,
		HostKeyCallback: recordFP,
		ConnectTimeout:  settings.ConnectTimeout,
		CommandTimeout:  settings.CommandTimeout,
	})
	if err != nil {
		return hostexec.BootstrapResult{}, fmt.Errorf("ssh bootstrap failed: %s", hostexec.FormatBootstrapError(err, output))
	}

	opsSigner, err := ssh.ParsePrivateKey([]byte(privateKey))
	if err != nil {
		return hostexec.BootstrapResult{}, fmt.Errorf("%w: %v", ErrInvalidSSHPrivateKey, err)
	}
	opsAuth := ssh.PublicKeys(opsSigner)

	if err := waitSSHReady(ctx, runner, endpoint, opsUser, opsAuth, recordFP, settings); err != nil {
		return hostexec.BootstrapResult{}, fmt.Errorf("ops user is not ready after bootstrap: %w", err)
	}
	if _, err := runner(ctx, sshCommandRequest{
		Endpoint:        endpoint,
		User:            opsUser,
		Command:         "docker --version",
		AuthMethod:      opsAuth,
		HostKeyCallback: recordFP,
		ConnectTimeout:  settings.ConnectTimeout,
		CommandTimeout:  settings.ConnectTimeout,
	}); err != nil {
		return hostexec.BootstrapResult{}, fmt.Errorf("bootstrap completed but docker is unavailable for ops user: %w", err)
	}

	return hostexec.BootstrapResult{
		PublicIP:          ip,
		EffectiveUser:     opsUser,
		EffectivePort:     sshPort,
		GeneratedSSHKey:   privateKey,
		GeneratedPassword: opsPassword,
		SSHKeyFingerprint: capturedFP,
	}, nil
}

func resolveInitialSSHAuth(sshKey string, password string) (ssh.AuthMethod, string, string, string, error) {
	key := strings.TrimSpace(sshKey)
	pass := strings.TrimSpace(password)

	if key != "" && pass != "" {
		return nil, "", "", "", ErrAmbiguousSSHAuth
	}

	if key != "" {
		signer, err := ssh.ParsePrivateKey([]byte(key))
		if err != nil {
			return nil, "", "", "", fmt.Errorf("%w: %v", ErrInvalidSSHPrivateKey, err)
		}
		publicKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		return ssh.PublicKeys(signer), key, publicKey, "key", nil
	}

	if pass != "" {
		privateKey, publicKey, err := hostexec.GenerateSSHKeyPair()
		if err != nil {
			return nil, "", "", "", err
		}
		return ssh.Password(pass), privateKey, publicKey, "password", nil
	}

	return nil, "", "", "", ErrMissingSSHAuth
}

func waitSSHReady(
	ctx context.Context,
	runner func(context.Context, sshCommandRequest) (string, error),
	endpoint string,
	user string,
	auth ssh.AuthMethod,
	hostKeyCallback ssh.HostKeyCallback,
	settings hostexec.SSHBootstrapConfig,
) error {
	var lastErr error
	deadline := time.Now().Add(settings.ReadyTimeout)

	for time.Now().Before(deadline) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}

		_, err := runner(ctx, sshCommandRequest{
			Endpoint:        endpoint,
			User:            user,
			Command:         "echo pc_ssh_ready",
			AuthMethod:      auth,
			HostKeyCallback: hostKeyCallback,
			ConnectTimeout:  settings.ConnectTimeout,
			CommandTimeout:  settings.ConnectTimeout,
		})
		if err == nil {
			return nil
		}
		lastErr = err

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settings.ReadyInterval):
		}
	}

	if lastErr == nil {
		lastErr = errors.New("ssh readiness timeout")
	}
	return fmt.Errorf("ssh not ready for %s@%s: %w", user, endpoint, lastErr)
}

func runSSHCommand(ctx context.Context, req sshCommandRequest) (string, error) {
	if req.Endpoint == "" {
		return "", errors.New("missing ssh endpoint")
	}
	if req.User == "" {
		return "", errors.New("missing ssh user")
	}
	if req.AuthMethod == nil {
		return "", errors.New("missing ssh auth method")
	}
	if req.HostKeyCallback == nil {
		return "", errors.New("missing ssh host key callback (use sshkeys.TOFUCallback; bootstrap recording mode passes an empty fingerprint)")
	}
	if req.ConnectTimeout <= 0 {
		req.ConnectTimeout = 10 * time.Second
	}
	if req.CommandTimeout <= 0 {
		req.CommandTimeout = 30 * time.Second
	}

	dialer := &net.Dialer{Timeout: req.ConnectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", req.Endpoint)
	if err != nil {
		return "", err
	}

	clientConfig := &ssh.ClientConfig{
		User:            req.User,
		Auth:            []ssh.AuthMethod{req.AuthMethod},
		HostKeyCallback: req.HostKeyCallback,
		Timeout:         req.ConnectTimeout,
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, req.Endpoint, clientConfig)
	if err != nil {
		_ = conn.Close()
		return "", err
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	type commandResult struct {
		out []byte
		err error
	}
	done := make(chan commandResult, 1)

	go func() {
		out, runErr := session.CombinedOutput(req.Command)
		done <- commandResult{out: out, err: runErr}
	}()

	timer := time.NewTimer(req.CommandTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		_ = client.Close()
		return "", ctx.Err()
	case <-timer.C:
		_ = client.Close()
		return "", fmt.Errorf("ssh command timeout after %s", req.CommandTimeout)
	case result := <-done:
		output := strings.TrimSpace(string(result.out))
		if result.err != nil {
			if output == "" {
				return output, result.err
			}
			return output, fmt.Errorf("%w: %s", result.err, hostexec.ShortOutput(output))
		}
		return output, nil
	}
}
