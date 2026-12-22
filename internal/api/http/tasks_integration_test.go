package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func TestTasksListScopedFilteredAndRedacted(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	alice := registerAndLogin(t, baseURL, "tasks-alice")
	ctx := context.Background()
	repos := testRepos(t, baseURL)

	aliceHostID, aliceGroupID := createHostAndGroup(t, baseURL, alice.Token, "tasks-alice")
	var aliceInstance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", alice.Token, map[string]any{
		"group_id":        aliceGroupID,
		"name":            "tasks-alice-instance",
		"status":          "stopped",
		"retention_state": "active",
	}, http.StatusCreated, &aliceInstance)
	aliceInstanceID, _ := aliceInstance["id"].(string)
	if aliceInstanceID == "" {
		t.Fatal("expected alice instance id")
	}

	// The core test edition allows one account. Seed a second owner directly to
	// verify that task listing and detail lookups cannot cross ownership bounds.
	bobHost := &domain.Host{UserID: "bob-other-user", Name: "tasks-bob-host", AccessMode: domain.AccessModeSSH, Status: domain.HostStatusRunning}
	if err := repos.Hosts.Save(ctx, bobHost); err != nil {
		t.Fatalf("save bob host: %v", err)
	}
	bobGroup := &domain.Group{UserID: "bob-other-user", HostID: bobHost.ID, Name: "tasks-bob-group", Status: domain.GroupStatusRunning}
	if err := repos.Groups.Save(ctx, bobGroup); err != nil {
		t.Fatalf("save bob group: %v", err)
	}
	bobHostID, bobGroupID := bobHost.ID, bobGroup.ID

	aliceTask := &domain.Task{
		Type:           domain.TaskTypeStartInstance,
		Status:         domain.TaskStatusSucceeded,
		InstanceID:     aliceInstanceID,
		GroupID:        aliceGroupID,
		HostID:         aliceHostID,
		Payload:        map[string]any{"secret_payload_value": "must-not-be-returned"},
		IdempotencyKey: "alice-idempotency-key",
		MaxRetries:     3,
	}
	aliceHostTask := &domain.Task{
		Type:           domain.TaskTypeProvisionHost,
		Status:         domain.TaskStatusFailed,
		GroupID:        aliceGroupID,
		HostID:         aliceHostID,
		ErrorMessage:   "fixture failure",
		Payload:        map[string]any{"password": "must-not-be-returned"},
		IdempotencyKey: "alice-host-idempotency-key",
	}
	bobTask := &domain.Task{
		Type:       domain.TaskTypeStartInstance,
		Status:     domain.TaskStatusSucceeded,
		InstanceID: "",
		GroupID:    bobGroupID,
		HostID:     bobHostID,
		Payload:    map[string]any{"secret_payload_value": "bob-secret"},
	}
	for _, task := range []*domain.Task{aliceTask, aliceHostTask, bobTask} {
		if err := repos.Tasks.Save(ctx, task); err != nil {
			t.Fatalf("save task: %v", err)
		}
	}

	var listed struct {
		Items []map[string]any `json:"items"`
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?limit=50", alice.Token, nil, http.StatusOK, &listed)
	if len(listed.Items) != 2 {
		t.Fatalf("expected 2 alice tasks, got %d: %+v", len(listed.Items), listed.Items)
	}
	seen := map[string]map[string]any{}
	for _, item := range listed.Items {
		id, _ := item["id"].(string)
		seen[id] = item
		if _, ok := item["payload"]; ok {
			t.Fatalf("task %s leaked payload: %+v", id, item)
		}
		if _, ok := item["idempotency_key"]; ok {
			t.Fatalf("task %s leaked idempotency_key: %+v", id, item)
		}
		if _, ok := item["worker_id"]; ok {
			t.Fatalf("task %s leaked worker_id: %+v", id, item)
		}
	}
	if seen[aliceTask.ID] == nil || seen[aliceHostTask.ID] == nil {
		t.Fatalf("missing alice tasks in list: %+v", listed.Items)
	}
	if seen[bobTask.ID] != nil {
		t.Fatal("bob task leaked into alice list")
	}

	var filtered struct {
		Items []map[string]any `json:"items"`
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?status=failed&type=provision_host&host_id="+aliceHostID, alice.Token, nil, http.StatusOK, &filtered)
	if len(filtered.Items) != 1 || filtered.Items[0]["id"] != aliceHostTask.ID {
		t.Fatalf("unexpected filtered tasks: %+v", filtered.Items)
	}
	if filtered.Items[0]["error_message"] != "fixture failure" {
		t.Fatalf("expected error message, got %+v", filtered.Items[0])
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?instance_id="+aliceInstanceID, alice.Token, nil, http.StatusOK, &filtered)
	if len(filtered.Items) != 1 || filtered.Items[0]["id"] != aliceTask.ID {
		t.Fatalf("unexpected instance filter tasks: %+v", filtered.Items)
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?group_id="+aliceGroupID, alice.Token, nil, http.StatusOK, &filtered)
	if len(filtered.Items) != 2 {
		t.Fatalf("expected 2 group tasks, got %+v", filtered.Items)
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?group_id="+bobGroupID, alice.Token, nil, http.StatusOK, &filtered)
	if len(filtered.Items) != 0 {
		t.Fatalf("bob group tasks leaked to alice: %+v", filtered.Items)
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?status=bogus", alice.Token, nil, http.StatusBadRequest, nil)
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?type=bogus", alice.Token, nil, http.StatusBadRequest, nil)
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks?limit=0", alice.Token, nil, http.StatusBadRequest, nil)

	var detail map[string]any
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks/"+aliceTask.ID, alice.Token, nil, http.StatusOK, &detail)
	if detail["id"] != aliceTask.ID || detail["type"] != "start_instance" || detail["status"] != "succeeded" {
		t.Fatalf("unexpected task detail: %+v", detail)
	}
	if _, ok := detail["payload"]; ok {
		t.Fatalf("task detail leaked payload: %+v", detail)
	}
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks/"+bobTask.ID, alice.Token, nil, http.StatusNotFound, nil)
	doJSONAuth(t, http.MethodGet, baseURL+"/api/tasks/missing-task", alice.Token, nil, http.StatusNotFound, nil)
	doJSON(t, http.MethodGet, baseURL+"/api/tasks", nil, http.StatusUnauthorized, nil)
}

func TestInstanceActionBusyReturnsConflict(t *testing.T) {
	baseURL, shutdown := startTestApp(t)
	defer shutdown()

	user := registerAndLogin(t, baseURL, "task-busy")
	hostID, groupID := createHostAndGroup(t, baseURL, user.Token, "task-busy")
	var instance map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances", user.Token, map[string]any{
		"group_id":        groupID,
		"name":            "busy-instance",
		"status":          "stopped",
		"retention_state": "active",
		"container_id":    "pc-busy-fixture",
	}, http.StatusCreated, &instance)
	instanceID, _ := instance["id"].(string)
	if instanceID == "" {
		t.Fatal("expected instance id")
	}

	future := time.Now().UTC().Add(time.Hour)
	blocker := &domain.Task{
		Type:        domain.TaskTypeBackupManual,
		Status:      domain.TaskStatusPending,
		InstanceID:  instanceID,
		GroupID:     groupID,
		HostID:      hostID,
		ScheduledAt: &future,
	}
	if err := testRepos(t, baseURL).Tasks.Save(context.Background(), blocker); err != nil {
		t.Fatalf("save blocker task: %v", err)
	}

	var response map[string]any
	doJSONAuth(t, http.MethodPost, baseURL+"/api/instances/"+instanceID+"/start", user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "wait for the current") {
		t.Fatalf("unexpected busy error: %+v", response)
	}
	doJSONAuth(t, http.MethodDelete, baseURL+"/api/instances/"+instanceID, user.Token, nil, http.StatusConflict, &response)
	if msg, _ := response["error"].(string); !strings.Contains(msg, "wait for the current") {
		t.Fatalf("unexpected destroy conflict error: %+v", response)
	}
}
