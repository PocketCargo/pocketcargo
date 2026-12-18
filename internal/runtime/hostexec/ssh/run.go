package sshexec

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
)

// RunInput executes one command using either an existing private key or a
// one-time password. It is used by host bootstrap before the runtime owner key
// exists. The returned fingerprint is the observed host key on first contact.
type RunInput struct {
	IP                  string
	User                string
	Port                int
	SSHKey              string
	Password            string
	ExpectedFingerprint string
	Command             string
	Timeout             time.Duration
}

type RunResult struct {
	Output      string
	Fingerprint string
}

func Run(ctx context.Context, input RunInput) (RunResult, error) {
	ip := strings.TrimSpace(input.IP)
	if ip == "" {
		return RunResult{}, ErrMissingSSHHost
	}
	user := strings.TrimSpace(input.User)
	if user == "" {
		user = "root"
	}
	port := input.Port
	if port <= 0 {
		port = 22
	}
	command := strings.TrimSpace(input.Command)
	if command == "" {
		return RunResult{}, errors.New("ssh command is required")
	}

	auth, _, _, _, err := resolveInitialSSHAuth(input.SSHKey, input.Password)
	if err != nil {
		return RunResult{}, err
	}

	settings := hostexec.ResolveSSHBootstrapConfig()
	timeout := input.Timeout
	if timeout <= 0 {
		timeout = settings.CommandTimeout
	}
	captured := ""
	fingerprint := strings.TrimSpace(input.ExpectedFingerprint)
	callback := sshkeys.TOFUCallback(fingerprint, func(observed string) error {
		captured = observed
		return nil
	})

	output, err := runSSHCommand(ctx, sshCommandRequest{
		Endpoint:        net.JoinHostPort(ip, strconv.Itoa(port)),
		User:            user,
		Command:         command,
		AuthMethod:      auth,
		HostKeyCallback: callback,
		ConnectTimeout:  settings.ConnectTimeout,
		CommandTimeout:  timeout,
	})
	if captured != "" {
		fingerprint = captured
	}
	return RunResult{Output: output, Fingerprint: fingerprint}, err
}
