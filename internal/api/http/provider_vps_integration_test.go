package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

// The fixture substitutes only the paid API and administrator key delivery.
// Provisioning tasks, ordinary-owner SSH, asset transfer/init, agent and delete
// handlers run unchanged against an explicitly selected dedicated account.
type rootlessVPSProvider struct {
	controller *domain.Host
	repos      store.Repositories
	mu         sync.Mutex
	hostID     string
	publicKey  string
	calls      int
	deleted    bool
}

func (p *rootlessVPSProvider) Name() string { return "digitalocean" }
func (p *rootlessVPSProvider) Provision(ctx context.Context, in appkit.HostProvisionInput) (appkit.HostProvisionResult, error) {
	if in.UserData == "" || in.SSHPublicKey == "" || in.Credentials["root_password"] != "" {
		return appkit.HostProvisionResult{}, errors.New("invalid provider credential boundary")
	}
	p.mu.Lock()
	p.hostID = in.HostID
	p.publicKey = in.SSHPublicKey
	p.calls++
	p.mu.Unlock()
	host, err := p.repos.Hosts.GetByID(ctx, in.HostID)
	if err != nil {
		return appkit.HostProvisionResult{}, err
	}
	host.SSHPort = p.controller.SSHPort
	if err = p.repos.Hosts.Save(ctx, host); err != nil {
		return appkit.HostProvisionResult{}, err
	}
	runner, err := hostruntime.New(p.controller)
	if err != nil {
		return appkit.HostProvisionResult{}, err
	}
	_, err = runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; file="$HOME/.ssh/authorized_keys"; test -f "$file"; test ! -L "$file"; grep -Fxq -- "$1" "$file" || printf '\n%s\n' "$1" >> "$file"`, "pc-test-authorize", in.SSHPublicKey}})
	if err != nil {
		return appkit.HostProvisionResult{}, err
	}
	return appkit.HostProvisionResult{ProviderHostID: "fixture-" + in.HostID, IP: p.controller.IP, Region: "fixture"}, nil
}
func (p *rootlessVPSProvider) FindHost(context.Context, string, map[string]string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hostID == "" || p.deleted {
		return "", nil
	}
	return "fixture-" + p.hostID, nil
}
func (p *rootlessVPSProvider) Destroy(ctx context.Context, id string, _ map[string]string) error {
	p.mu.Lock()
	if p.deleted {
		p.mu.Unlock()
		return nil
	}
	hostID := p.hostID
	public := p.publicKey
	p.mu.Unlock()
	if hostID == "" {
		return nil
	}
	if id != "fixture-"+hostID {
		return errors.New("fixture refuses foreign resource deletion")
	}
	host, err := p.repos.Hosts.GetByID(ctx, hostID)
	if err != nil {
		return err
	}
	if host.RuntimeProfile != nil {
		if err = agentexec.Uninstall(ctx, host); err != nil {
			return err
		}
	}
	runner, err := hostruntime.New(p.controller)
	if err != nil {
		return err
	}
	_, err = runner.Run(ctx, hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `set -eu; umask 077; file="$HOME/.ssh/authorized_keys"; temp=$(mktemp "$HOME/.ssh/.pc-test-key.XXXXXXXX"); trap 'rm -f "$temp"' EXIT; awk -v key="$1" '$0!=key' "$file" > "$temp"; chmod 600 "$temp"; mv -f "$temp" "$file"`, "pc-test-revoke", public}})
	if err == nil {
		p.mu.Lock()
		p.deleted = true
		p.mu.Unlock()
	}
	return err
}

func TestRootlessProviderBootstrapVPS(t *testing.T) {
	if os.Getenv("PC_PROVIDER_VPS_TEST") != "1" {
		t.Skip("dedicated prepared Linux account and local assets required")
	}
	spec, err := hostsetup.LoadProviderSpec(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(os.Getenv("PC_ATTACH_TEST_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(os.Getenv("PC_ATTACH_TEST_PORT"))
	if err != nil {
		t.Fatal(err)
	}
	controller := &domain.Host{AccessMode: domain.AccessModeSSH, IP: os.Getenv("PC_ATTACH_TEST_ADDRESS"), SSHPort: port, SSHUser: spec.Owner, SSHKey: string(key), SSHKeyFingerprint: os.Getenv("PC_ATTACH_TEST_FINGERPRINT")}
	if controller.SSHKeyFingerprint == "" {
		t.Fatal("verified fingerprint required for test controller")
	}
	t.Setenv("POCKETCARGO_DIGITALOCEAN_TOKEN", "fixture-no-paid-API")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "http://127.0.0.1:1")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "isolated-provider-fixture-secret")
	base, shutdown := startTestApp(t)
	defer shutdown()
	repos := testRepos(t, base)
	value, _ := testBuilders.Load(base)
	builder := value.(*appkit.Builder)
	provider := &rootlessVPSProvider{controller: controller, repos: repos}
	builder.RegisterHostProvisioner(provider)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := builder.RunStopHooks(ctx); err != nil {
			t.Error(err)
		}
		provider.mu.Lock()
		id := provider.hostID
		provider.mu.Unlock()
		if id != "" {
			if err := provider.Destroy(ctx, "fixture-"+id, nil); err != nil {
				t.Errorf("fixture cleanup: %v", err)
			}
		}
	}()
	user := registerAndLogin(t, base, "provider-vps")
	var created vpsCreateResponse
	doJSONAuth(t, http.MethodPost, base+"/api/vps", user.Token, map[string]any{"name": "provider-vps-fixture", "provider": "digitalocean", "access_mode": "ssh", "region": "sgp1", "provider_size": "s-1vcpu-1gb"}, http.StatusCreated, &created)
	wait := func(id string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Minute)
		for time.Now().Before(deadline) {
			task := getTask(t, base, id)
			if task.Status == domain.TaskStatusSucceeded {
				return
			}
			if task.Status == domain.TaskStatusFailed || task.RetryCount > 0 {
				t.Fatalf("provider task failed: %s", task.ErrorMessage)
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatal("provider task timeout")
	}
	wait(created.TaskID)
	host, err := repos.Hosts.GetByID(context.Background(), created.HostID)
	if err != nil {
		t.Fatal(err)
	}
	if host.Status != domain.HostStatusRunning || host.SSHUser != spec.Owner || host.SSHPassword != "" || host.RuntimeProfile == nil || host.RuntimeProfile.Kind != "rootless" || host.SSHKeyFingerprint != controller.SSHKeyFingerprint {
		t.Fatal("host not ready through ordinary-owner provider path")
	}
	provider.mu.Lock()
	calls := provider.calls
	provider.mu.Unlock()
	if calls != 1 {
		t.Fatalf("provider created %d resources", calls)
	}
	t.Log("PASS provider task: fixed ordinary-owner key, pinned fingerprint, actual SSH initialization, tools image and agent ack")
	var response map[string]any
	doJSONAuth(t, http.MethodDelete, base+"/api/vps/"+created.VPSID, user.Token, nil, http.StatusOK, &response)
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		host, err = repos.Hosts.GetByID(context.Background(), created.HostID)
		if err != nil {
			t.Fatal(err)
		}
		if host.Status == domain.HostStatusDeleted {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if host.Status != domain.HostStatusDeleted || host.ProviderHostID != "" {
		t.Fatal("provider deletion did not clear saved resource")
	}
	t.Log(fmt.Sprintf("PASS provider deletion hook and test-key revocation; runtime owner UID %d", host.RuntimeProfile.OwnerUID))
}
