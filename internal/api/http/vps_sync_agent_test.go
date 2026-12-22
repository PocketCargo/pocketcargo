package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestVPSSyncAgentEndpointValidation(t *testing.T) {
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "https://fixture.invalid")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "fixture-only-hmac-secret")
	baseURL, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, baseURL, "sync-agent")
	repos := testRepos(t, baseURL)
	ctx := context.Background()

	host := &domain.Host{
		UserID:     user.UserID,
		Name:       "sync-agent-host",
		AccessMode: domain.AccessModeSSH,
		IP:         "203.0.113.1",
		SetupMode:  domain.HostSetupBootstrapRootless,
		Status:     domain.HostStatusProvisioning,
	}
	if err := repos.Hosts.Save(ctx, host); err != nil {
		t.Fatalf("save host: %v", err)
	}
	group := &domain.Group{
		UserID: user.UserID,
		HostID: host.ID,
		Name:   "sync-agent-vps",
		Status: domain.GroupStatusProvisioning,
	}
	if err := repos.Groups.Save(ctx, group); err != nil {
		t.Fatalf("save group: %v", err)
	}

	var response map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/sync-agent", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "must be running") {
		t.Fatalf("unexpected non-running error: %v", response)
	}

	host.Status = domain.HostStatusRunning
	group.Status = domain.GroupStatusRunning
	if err := repos.Hosts.Save(ctx, host); err != nil {
		t.Fatalf("save running host: %v", err)
	}
	if err := repos.Groups.Save(ctx, group); err != nil {
		t.Fatalf("save running group: %v", err)
	}
	future := time.Now().UTC().Add(time.Hour)
	upgradeTask := &domain.Task{Type: domain.TaskTypeUpgradeAgent, Status: domain.TaskStatusPending, HostID: host.ID, GroupID: group.ID, ScheduledAt: &future}
	if err := repos.Tasks.Save(ctx, upgradeTask); err != nil {
		t.Fatalf("save pending upgrade task: %v", err)
	}
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/sync-agent", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "active backup-agent upgrade") {
		t.Fatalf("unexpected active-upgrade error: %v", response)
	}
	upgradeTask.Status = domain.TaskStatusFailed
	if err := repos.Tasks.Save(ctx, upgradeTask); err != nil {
		t.Fatalf("mark upgrade task failed: %v", err)
	}
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/sync-agent", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "host ssh key is missing") {
		t.Fatalf("unexpected host error: %v", response)
	}

	doJSON(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/sync-agent", nil, http.StatusUnauthorized, &response)
}
