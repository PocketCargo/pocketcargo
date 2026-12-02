package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceexec"
)

// Holds an isolated real control plane for the opt-in browser acceptance script.
// Session credentials are written only to an explicitly provided private file.
func TestRootlessAcceptanceUI(t *testing.T) {
	state := os.Getenv("PC_ACCEPTANCE_UI_STATE")
	if state == "" {
		t.Skip("browser acceptance fixture is opt-in")
	}
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "http://127.0.0.1:1")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "isolated-browser-acceptance-secret")
	// Browser coverage exercises real instance processes; final backup is a
	// fixture here. Real S3/HMAC is covered by the separate Linux opt-in suite.
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "true")
	t.Setenv("POCKETCARGO_BACKUP_ROOT", t.TempDir())
	if image := os.Getenv("PC_ROOTLESS_TEST_APP"); image != "" {
		t.Setenv("POCKETCARGO_INSTANCE_IMAGE", image)
	}
	base, shutdown := startTestApp(t)
	defer shutdown()
	email := fmt.Sprintf("pc-accept-ui-%d@example.com", time.Now().UnixNano())
	password := "Acceptance-Passw0rd!"
	var created map[string]any
	doJSONOneOf(t, http.MethodPost, base+"/api/collections/users/records", map[string]any{"email": email, "password": password, "passwordConfirm": password}, []int{http.StatusOK, http.StatusCreated}, &created)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		// Stop task execution before reading cleanup coordinates, so a browser
		// failure cannot race a still-running attach/start task.
		if value, ok := testBuilders.Load(base); ok {
			if builder, ok := value.(*appkit.Builder); ok {
				if err := builder.RunStopHooks(ctx); err != nil {
					t.Errorf("stop acceptance tasks: %v", err)
				}
			}
		}
		repos := testRepos(t, base)
		userID, _ := created["id"].(string)
		hosts, err := repos.Hosts.ListByUser(ctx, userID, 2000)
		if err != nil {
			t.Errorf("cleanup hosts: %v", err)
			return
		}
		groups, err := repos.Groups.ListByUser(ctx, userID, 2000)
		if err != nil {
			t.Errorf("cleanup groups: %v", err)
			return
		}
		for _, host := range hosts {
			if host.RuntimeProfile == nil {
				continue
			}
			for _, group := range groups {
				if group.HostID != host.ID {
					continue
				}
				instances, err := repos.Instances.ListByGroup(ctx, group.ID, 2000)
				if err != nil {
					t.Errorf("cleanup instances: %v", err)
					continue
				}
				for _, instance := range instances {
					if instance.ContainerID != "" {
						executor, err := instanceexec.NewForHost(host)
						if err != nil {
							t.Error(err)
							continue
						}
						if err = executor.Destroy(ctx, instanceexec.OperationInput{InstanceID: instance.ID, ContainerID: instance.ContainerID}); err != nil {
							t.Errorf("cleanup container: %v", err)
						}
					}
					mapped, err := dataio.New(host)
					if err != nil {
						t.Error(err)
						continue
					}
					if _, err = mapped.Run(ctx, `rm -rf -- "$1"`, nil, path.Join(host.RuntimeProfile.InstanceRoot, instance.ID)); err != nil {
						t.Errorf("cleanup data: %v", err)
					}
				}
			}
			if err = agentexec.Uninstall(ctx, host); err != nil {
				t.Errorf("cleanup agent: %v", err)
			}
		}
	}()
	data, err := json.Marshal(map[string]string{"base_url": base, "email": email, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(state, data, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(state)
	deadline := time.Now().Add(20 * time.Minute)
	for time.Now().Before(deadline) {
		if result, readErr := os.ReadFile(state + ".done"); readErr == nil {
			os.Remove(state + ".done")
			if string(result) != "passed" {
				t.Error("browser acceptance reported failure; inspect its private log")
			}
			t.Log("browser acceptance handoff completed")
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("browser acceptance timed out")
}
