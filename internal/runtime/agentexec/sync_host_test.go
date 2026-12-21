package agentexec

import (
	"context"
	"errors"
	"testing"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestSyncHostConfigRequiresRuntimeConfiguration(t *testing.T) {
	err := SyncHostConfig(context.Background(), &domain.Host{AccessMode: domain.AccessModeSSH}, corecfg.BackupRuntimeConfig{})
	if !errors.Is(err, ErrAgentRuntimeDisabled) {
		t.Fatalf("expected ErrAgentRuntimeDisabled, got %v", err)
	}
}

func TestSyncHostConfigRejectsUnmanageableLegacyHost(t *testing.T) {
	cfg := corecfg.BackupRuntimeConfig{AdminURL: "https://fixture.invalid", HMACSecret: "fixture-only"}
	err := SyncHostConfig(context.Background(), &domain.Host{AccessMode: domain.AccessModeSSH}, cfg)
	if !errors.Is(err, ErrAgentHostUnmanageable) {
		t.Fatalf("expected ErrAgentHostUnmanageable, got %v", err)
	}
}
