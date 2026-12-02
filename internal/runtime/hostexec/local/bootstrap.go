package localexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
)

var ErrLocalBootstrapRequiresRoot = errors.New("local host bootstrap requires root privileges")

type Executor struct {
	run    func(context.Context, string) (string, error)
	isRoot func() bool
}

func New() hostexec.Executor {
	return &Executor{
		run: runLocalBashScript,
		isRoot: func() bool {
			return os.Geteuid() == 0
		},
	}
}

func (e *Executor) Bootstrap(ctx context.Context, input hostexec.BootstrapInput) (hostexec.BootstrapResult, error) {
	if e.isRoot != nil && !e.isRoot() {
		return hostexec.BootstrapResult{}, ErrLocalBootstrapRequiresRoot
	}

	opsUser, err := hostexec.ResolveOpsUser()
	if err != nil {
		return hostexec.BootstrapResult{}, err
	}

	privateKey, publicKey, err := hostexec.GenerateSSHKeyPair()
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
		Mode:              hostexec.BootstrapModeLocal,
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

	run := e.run
	if run == nil {
		run = runLocalBashScript
	}
	output, err := run(ctx, bashScript)
	if err != nil {
		message := hostexec.FormatBootstrapError(err, output)
		return hostexec.BootstrapResult{}, fmt.Errorf("local bootstrap failed: %s", message)
	}

	return hostexec.BootstrapResult{
		EffectiveUser:     opsUser,
		EffectivePort:     22,
		GeneratedSSHKey:   privateKey,
		GeneratedPassword: opsPassword,
		PublicIP:          input.IP,
	}, nil
}

func runLocalBashScript(ctx context.Context, bashScript string) (string, error) {
	cmd := exec.CommandContext(ctx, "bash", "-lc", bashScript)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	output := stdout.String()
	if stderr.Len() > 0 {
		if output != "" && output[len(output)-1] != '\n' {
			output += "\n"
		}
		output += stderr.String()
	}

	return output, err
}
