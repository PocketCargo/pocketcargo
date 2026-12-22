//go:build linux

package agentexec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

func TestRootlessAgentConfigLifecycle(t *testing.T) {
	if os.Getenv("PC_ROOTLESS_AGENT_ONLY") != "1" {
		t.Skip("prepared isolated rootless runtime required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	report, err := hostruntime.Probe(ctx, &domain.Host{AccessMode: domain.AccessModeLocal})
	if err != nil || !report.RuntimeAvailable {
		t.Fatalf("runtime prerequisites: %v", err)
	}
	root := t.TempDir()
	profile := report.Profile
	profile.InstanceRoot = filepath.Join(root, "instances")
	profile.ConfigRoot = filepath.Join(root, "config")
	profile.StateRoot = filepath.Join(root, "state")
	profile.ToolsImage = os.Getenv("PC_ROOTLESS_TEST_TOOLS")
	host := &domain.Host{ID: "p3-config-lifecycle", AccessMode: domain.AccessModeLocal, RuntimeProfile: profile}
	runtime, err := newContainerRuntime(host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = runtime.runner.Docker(cleanup, "rm", "--force", runtime.name)
	}()
	cfg := corecfg.BackupRuntimeConfig{AdminURL: "http://127.0.0.1:1", HMACSecret: "fixture-only-not-a-production-key"}
	if err = Install(ctx, host, cfg); err != nil {
		t.Fatal(err)
	}
	policy, err := runtime.runner.Docker(ctx, "inspect", "--format", "{{.HostConfig.RestartPolicy.Name}}", runtime.name)
	if err != nil || strings.TrimSpace(string(policy.Stdout)) != "always" {
		t.Fatalf("rootless agent restart policy = %q, err=%v", strings.TrimSpace(string(policy.Stdout)), err)
	}
	rotated := cfg
	rotated.HMACSecret = "fixture-only-rotated-not-a-production-key"
	if err = SyncHostConfig(ctx, host, rotated); err != nil {
		t.Fatal("sync rotated host config:", err)
	}
	rawConfig, err := os.ReadFile(filepath.Join(profile.ConfigRoot, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawConfig), rotated.HMACSecret) {
		t.Fatal("host agent config did not receive the rotated HMAC secret")
	}
	instance := &domain.Instance{ID: "p3-config-instance", Status: domain.InstanceStatusStopped, BackupMode: "daily_full", CurrentGeneration: "reserved-generation"}
	if err = SyncInstanceConfig(ctx, host, instance, cfg); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(profile.ConfigRoot, "instances", instance.ID+".json")
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("instance configuration is not private")
	}
	if err = RemoveInstanceConfig(ctx, host, instance.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("instance configuration was not removed")
	}
	if err = RemoveInstanceConfig(ctx, host, instance.ID); err != nil {
		t.Fatal("remove retry:", err)
	}
	t.Log("PASS private instance config sync, acknowledged removal and idempotent retry")
}
