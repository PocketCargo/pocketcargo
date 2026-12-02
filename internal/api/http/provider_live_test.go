package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/provider/digitalocean"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

// Explicit paid acceptance: at most one temporary 1GB Droplet. On every exit,
// stop tasks and reconcile/delete only this test user's stable host tags.
func TestDigitalOceanRootlessLive(t *testing.T) {
	if os.Getenv("PC_DO_ROOTLESS_LIVE_TEST") != "1" {
		t.Skip("explicit paid DO acceptance and pinned local assets required")
	}
	if os.Getenv("POCKETCARGO_DIGITALOCEAN_TOKEN") == "" {
		t.Fatal("DO test token required")
	}
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "http://127.0.0.1:1")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "isolated-do-acceptance-secret")
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "do-rootless-live")
	repos := testRepos(t, base)
	value, _ := testBuilders.Load(base)
	builder := value.(*appkit.Builder)
	credentials := map[string]string{"token": os.Getenv("POCKETCARGO_DIGITALOCEAN_TOKEN")}
	provider := digitalocean.New()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := builder.RunStopHooks(cleanup); err != nil {
			t.Error(err)
		}
		hosts, err := repos.Hosts.ListByUser(cleanup, user.UserID, 10)
		if err != nil {
			t.Errorf("DO cleanup lookup failed: %v", err)
			return
		}
		for _, host := range hosts {
			id := host.ProviderHostID
			if id == "" {
				id, err = provider.FindHost(cleanup, host.ID, credentials)
				if err != nil {
					t.Errorf("DO cleanup reconcile host tag pocketcargo-host-%s: %v", host.ID, err)
					continue
				}
			}
			if id != "" {
				if err = provider.Destroy(cleanup, id, credentials); err != nil {
					t.Errorf("DO cleanup resource %s host tag pocketcargo-host-%s: %v", id, host.ID, err)
				}
			}
		}
	}()
	var created vpsCreateResponse
	doJSONAuth(t, http.MethodPost, base+"/api/vps", user.Token, map[string]any{"name": fmt.Sprintf("pc-rootless-%d", time.Now().Unix()), "provider": "digitalocean", "access_mode": "ssh", "region": "sgp1", "provider_size": "s-1vcpu-1gb"}, http.StatusCreated, &created)
	deadline := time.Now().Add(25 * time.Minute)
	for time.Now().Before(deadline) {
		task := getTask(t, base, created.TaskID)
		if task.Status == domain.TaskStatusSucceeded {
			break
		}
		if task.Status == domain.TaskStatusFailed || task.RetryCount > 0 {
			t.Fatalf("live provider bootstrap failed: %s", task.ErrorMessage)
		}
		time.Sleep(time.Second)
	}
	host, err := repos.Hosts.GetByID(context.Background(), created.HostID)
	if err != nil {
		t.Fatal(err)
	}
	if host.Status != domain.HostStatusRunning || host.ProviderHostID == "" || host.RuntimeProfile == nil || host.RuntimeProfile.Kind != "rootless" || host.SSHUser == "root" || host.SSHPassword != "" {
		t.Fatal("live Droplet did not complete ordinary-user handoff")
	}
	runner, err := hostruntime.New(host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runner.Run(context.Background(), hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `test "$(id -u)" -gt 0; for group in $(id -Gn); do case "$group" in root|sudo|wheel|docker) exit 1;; esac; done`}}); err != nil {
		t.Fatal("live runtime owner has unexpected privilege")
	}
	t.Log("PASS real DigitalOcean create, cloud-init administrator preparation, ordinary-user SSH asset initialization, pinned endpoint and agent acknowledgement")
	doJSONAuth(t, http.MethodDelete, base+"/api/vps/"+created.VPSID, user.Token, nil, http.StatusOK, nil)
	deadline = time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		host, err = repos.Hosts.GetByID(context.Background(), created.HostID)
		if err != nil {
			t.Fatal(err)
		}
		if host.Status == domain.HostStatusDeleted && host.ProviderHostID == "" {
			t.Log("PASS real DigitalOcean deletion hook and resource identity clearing")
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("live Droplet deletion did not finish")
}
