package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func writeUpgradeReleaseManifest(t *testing.T, release, toolsImage string) string {
	t.Helper()
	dir := t.TempDir()
	manifest := map[string]any{
		"schema":       1,
		"release":      release,
		"os":           "linux",
		"architecture": "amd64",
		"binary":       map[string]string{"url": "https://example.invalid/pocketcargo-linux-amd64", "sha256": strings.Repeat("1", 64)},
		"docker":       map[string]string{"url": "https://example.invalid/docker.tgz", "sha256": strings.Repeat("2", 64)},
		"rootless":     map[string]string{"url": "https://example.invalid/rootless.tgz", "sha256": strings.Repeat("3", 64)},
		"tools_image":  toolsImage,
	}
	payload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "pocketcargo-install-linux-amd64.json")
	if err := os.WriteFile(target, payload, 0600); err != nil {
		t.Fatal(err)
	}
	return target
}

func fixtureRootlessHostProfile(t *testing.T, toolsImage string) *domain.HostRuntimeProfile {
	t.Helper()
	root := t.TempDir()
	fakeDocker := filepath.Join(root, "docker")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--host\" ]; then shift 2; fi\n" +
		"case \"$1 $2\" in\n" +
		"  \"ps --all\") exit 0;;\n" +
		"  \"image inspect\") exit 1;;\n" +
		"esac\n" +
		"exit 1\n"
	if err := os.WriteFile(fakeDocker, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	runtimeDir := fmt.Sprintf("/run/user/%d", uid)
	return &domain.HostRuntimeProfile{
		Version:      1,
		Kind:         "rootless",
		OwnerUser:    "fixture",
		OwnerUID:     uid,
		OwnerGID:     os.Getegid(),
		HomeDir:      "/tmp",
		RuntimeDir:   runtimeDir,
		DockerBinary: fakeDocker,
		DockerSocket: runtimeDir + "/docker.sock",
		InstanceRoot: filepath.Join(root, "instances"),
		ConfigRoot:   filepath.Join(root, "config"),
		StateRoot:    filepath.Join(root, "state"),
		ToolsImage:   toolsImage,
	}
}

func saveRunningRootlessVPS(t *testing.T, baseURL, userID string, profile *domain.HostRuntimeProfile, hostStatus, groupStatus domain.HostStatus) (*domain.Host, *domain.Group) {
	t.Helper()
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	host := &domain.Host{
		UserID:         userID,
		Name:           fmt.Sprintf("upgrade-host-%d", suffix),
		AccessMode:     domain.AccessModeLocal,
		IP:             "127.0.0.1",
		SetupMode:      domain.HostSetupAttach,
		Status:         hostStatus,
		RuntimeProfile: profile,
	}
	if err := testRepos(t, baseURL).Hosts.Save(ctx, host); err != nil {
		t.Fatalf("save host: %v", err)
	}
	group := &domain.Group{
		UserID: userID,
		HostID: host.ID,
		Name:   fmt.Sprintf("upgrade-vps-%d", suffix),
		Status: domain.GroupStatus(groupStatus),
	}
	if err := testRepos(t, baseURL).Groups.Save(ctx, group); err != nil {
		t.Fatalf("save group: %v", err)
	}
	return host, group
}

func TestVPSUpgradeAgentValidationAndQueue(t *testing.T) {
	oldImage := "sha256:" + strings.Repeat("a", 64)
	targetImage := "ghcr.io/pocketcargo/pocketcargo-tools@sha256:" + strings.Repeat("b", 64)
	manifestPath := writeUpgradeReleaseManifest(t, "v0.2.1", targetImage)
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "https://fixture.invalid")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "fixture-only-hmac-secret")
	t.Setenv("POCKETCARGO_RELEASE_MANIFEST", manifestPath)
	baseURL, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, baseURL, "upgrade-agent")
	ctx := context.Background()

	// Non-rootless or non-running hosts cannot queue an upgrade.
	legacyHost, legacyGroup := saveRunningRootlessVPS(t, baseURL, user.UserID, nil, domain.HostStatusRunning, domain.HostStatusRunning)
	var response map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+legacyGroup.ID+"/upgrade-agent", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "pinned rootless runtime") {
		t.Fatalf("unexpected legacy host error: %+v", response)
	}
	_ = legacyHost

	_, notRunningGroup := saveRunningRootlessVPS(t, baseURL, user.UserID, fixtureRootlessHostProfile(t, oldImage), domain.HostStatusProvisioning, domain.HostStatusProvisioning)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+notRunningGroup.ID+"/upgrade-agent", user.Token, nil, http.StatusConflict, &response)

	// Same target digest is rejected without queueing a task.
	sameHost, sameGroup := saveRunningRootlessVPS(t, baseURL, user.UserID, fixtureRootlessHostProfile(t, targetImage), domain.HostStatusRunning, domain.HostStatusRunning)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+sameGroup.ID+"/upgrade-agent", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "already runs") {
		t.Fatalf("unexpected same-image error: %+v", response)
	}
	_ = sameHost

	// Busy host tasks reject the upgrade.
	busyHost, busyGroup := saveRunningRootlessVPS(t, baseURL, user.UserID, fixtureRootlessHostProfile(t, oldImage), domain.HostStatusRunning, domain.HostStatusRunning)
	future := time.Now().UTC().Add(time.Hour)
	blocker := &domain.Task{Type: domain.TaskTypeProvisionHost, Status: domain.TaskStatusPending, HostID: busyHost.ID, GroupID: busyGroup.ID, ScheduledAt: &future}
	if err := testRepos(t, baseURL).Tasks.Save(ctx, blocker); err != nil {
		t.Fatal(err)
	}
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+busyGroup.ID+"/upgrade-agent", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "wait for current host tasks") {
		t.Fatalf("unexpected busy error: %+v", response)
	}

	// Invalid release selections fail before queueing.
	host, group := saveRunningRootlessVPS(t, baseURL, user.UserID, fixtureRootlessHostProfile(t, oldImage), domain.HostStatusRunning, domain.HostStatusRunning)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/upgrade-agent", user.Token, map[string]any{"release": "latest"}, http.StatusBadRequest, &response)
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/upgrade-agent", user.Token, map[string]any{"release": "v0.2.2"}, http.StatusBadRequest, &response)

	// VPS detail exposes the current immutable pin read-only.
	var detail map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/vps/"+group.ID, user.Token, nil, http.StatusOK, &detail)
	if detail["runtime_tools_image"] != oldImage {
		t.Fatalf("unexpected runtime_tools_image: %+v", detail)
	}

	// Successful queue creates one upgrade_agent task with the resolved target.
	var queued map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/upgrade-agent", user.Token, map[string]any{}, http.StatusAccepted, &queued)
	if queued["status"] != "upgrade_queued" || queued["release"] != "v0.2.1" || queued["target_tools_image"] != targetImage {
		t.Fatalf("unexpected queue response: %+v", queued)
	}
	taskID, _ := queued["task_id"].(string)
	if taskID == "" {
		t.Fatal("expected task_id")
	}
	task, err := testRepos(t, baseURL).Tasks.GetByID(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Type != domain.TaskTypeUpgradeAgent || task.HostID != host.ID || task.GroupID != group.ID {
		t.Fatalf("unexpected upgrade task: %+v", task)
	}
	if task.Payload["release"] != "v0.2.1" || task.Payload["target_tools_image"] != targetImage || task.Payload["previous_tools_image"] != oldImage {
		t.Fatalf("unexpected upgrade task payload: %+v", task.Payload)
	}
	// Wait for the executor to settle the task against the fixture host.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		saved, err := testRepos(t, baseURL).Tasks.GetByID(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Status != domain.TaskStatusRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	doJSON(t, http.MethodPost, baseURL+"/api/vps/"+group.ID+"/upgrade-agent", nil, http.StatusUnauthorized, &response)
}
