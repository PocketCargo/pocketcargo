package config

import (
	"testing"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
)

func TestLoadAgentDownloadURL(t *testing.T) {
	original := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = original })

	t.Setenv("POCKETCARGO_AGENT_DOWNLOAD_URL", "")
	buildinfo.Version = "dev"
	if got := LoadBackupRuntime().AgentDownloadURL; got != DefaultAgentDownloadURL {
		t.Fatalf("development URL = %q, want %q", got, DefaultAgentDownloadURL)
	}

	buildinfo.Version = "v1.2.3"
	if got, want := LoadBackupRuntime().AgentDownloadURL, agentReleaseBaseURL+"/v1.2.3/pocketcargo-agent-linux-amd64"; got != want {
		t.Fatalf("release URL = %q, want %q", got, want)
	}

	buildinfo.Version = "v0.0.0-dev.gabc1234"
	if got := LoadBackupRuntime().AgentDownloadURL; got != DefaultAgentDownloadURL {
		t.Fatalf("snapshot URL = %q, want %q", got, DefaultAgentDownloadURL)
	}

	t.Setenv("POCKETCARGO_AGENT_DOWNLOAD_URL", "https://example.invalid/custom-agent")
	if got := LoadBackupRuntime().AgentDownloadURL; got != "https://example.invalid/custom-agent" {
		t.Fatalf("override URL = %q", got)
	}
}
