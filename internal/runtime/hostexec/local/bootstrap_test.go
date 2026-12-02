package localexec

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/runtime/hostexec"
)

func TestLocalBootstrapRunsScript(t *testing.T) {
	t.Setenv("POCKETCARGO_VM_INIT_SCRIPT_PATH", "")
	t.Setenv("POCKETCARGO_VM_INIT_OPS_USER", "pcops")

	called := false
	capturedScript := ""
	exec := &Executor{
		run: func(_ context.Context, script string) (string, error) {
			called = true
			capturedScript = script
			return "ok", nil
		},
		isRoot: func() bool { return true },
	}

	result, err := exec.Bootstrap(context.Background(), hostexec.BootstrapInput{})
	if err != nil {
		t.Fatalf("bootstrap failed: %v", err)
	}
	if !called {
		t.Fatalf("expected runner to be called")
	}
	if !strings.Contains(capturedScript, "POCKETCARGO_BOOTSTRAP_MODE=local") {
		t.Fatalf("expected local bootstrap mode in script")
	}
	if result.EffectiveUser != "pcops" {
		t.Fatalf("expected effective user pcops, got %q", result.EffectiveUser)
	}
	if strings.TrimSpace(result.GeneratedSSHKey) == "" {
		t.Fatalf("expected generated ssh key")
	}
}

func TestLocalBootstrapRequiresRoot(t *testing.T) {
	exec := &Executor{
		run: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("should not be called")
		},
		isRoot: func() bool { return false },
	}

	_, err := exec.Bootstrap(context.Background(), hostexec.BootstrapInput{})
	if !errors.Is(err, ErrLocalBootstrapRequiresRoot) {
		t.Fatalf("expected ErrLocalBootstrapRequiresRoot, got %v", err)
	}
}
