package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

type failingRootlessProvider struct {
	mu    sync.Mutex
	calls []appkit.HostProvisionInput
}

func (p *failingRootlessProvider) Name() string { return "digitalocean" }
func (p *failingRootlessProvider) Provision(ctx context.Context, input appkit.HostProvisionInput) (appkit.HostProvisionResult, error) {
	p.mu.Lock()
	p.calls = append(p.calls, input)
	p.mu.Unlock()
	return appkit.HostProvisionResult{ProviderHostID: "fixture-partial-42"}, errors.New("fixture provider readiness failure")
}
func (p *failingRootlessProvider) Destroy(context.Context, string, map[string]string) error {
	return nil
}

func providerManifestFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	header := make([]byte, 64)
	copy(header, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(header[16:], 2)
	binary.LittleEndian.PutUint16(header[18:], 62)
	binary.LittleEndian.PutUint32(header[20:], 1)
	binary.LittleEndian.PutUint16(header[52:], 64)
	artifact := func(name string, data []byte) domain.BootstrapArtifact {
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		return domain.BootstrapArtifact{Path: file, SHA256: hex.EncodeToString(hash[:])}
	}
	archive := artifact("tools.tar", []byte("fixture tools"))
	spec := domain.ProviderBootstrapSpec{Version: 1, Architecture: "amd64", Owner: "pcops", Binary: artifact("pocketcargo", header), Docker: artifact("docker.tgz", []byte("docker")), Rootless: artifact("rootless.tgz", []byte("rootless")), ToolsImage: "sha256:" + strings.Repeat("a", 64), ToolsArchive: &archive}
	raw, _ := json.Marshal(spec)
	filename := filepath.Join(root, "manifest.json")
	if err := os.WriteFile(filename, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestProviderRootlessPreflightAndSecretFreeCreation(t *testing.T) {
	t.Setenv("POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST", "")
	t.Setenv("POCKETCARGO_DIGITALOCEAN_TOKEN", "fixture-token")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "http://127.0.0.1:1")
	base, shutdown := startTestApp(t)
	defer shutdown()
	value, _ := testBuilders.Load(base)
	builder := value.(*appkit.Builder)
	provider := &failingRootlessProvider{}
	builder.RegisterHostProvisioner(provider)
	user := registerAndLogin(t, base, "provider-rootless")
	body := map[string]any{"name": "rootless-fixture", "provider": "digitalocean", "access_mode": "ssh", "region": "sgp1", "provider_size": "s-1vcpu-1gb"}
	doJSONAuth(t, http.MethodPost, base+"/api/vps", user.Token, body, http.StatusBadRequest, nil)
	repos := testRepos(t, base)
	hosts, err := repos.Hosts.ListByUser(context.Background(), user.UserID, 100)
	if err != nil || len(hosts) != 0 {
		t.Fatal("preflight created host records")
	}
	provider.mu.Lock()
	calls := len(provider.calls)
	provider.mu.Unlock()
	if calls != 0 {
		t.Fatal("preflight called paid provider")
	}
	manifest := providerManifestFixture(t)
	t.Setenv("POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST", manifest)
	var created vpsCreateResponse
	doJSONAuth(t, http.MethodPost, base+"/api/vps", user.Token, body, http.StatusCreated, &created)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		provider.mu.Lock()
		calls = len(provider.calls)
		provider.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	provider.mu.Lock()
	inputs := append([]appkit.HostProvisionInput(nil), provider.calls...)
	provider.mu.Unlock()
	if len(inputs) == 0 {
		t.Fatal("provider hook not dispatched")
	}
	input := inputs[0]
	if input.Credentials["root_password"] != "" || !strings.Contains(input.UserData, "disable_root: true") || input.SSHPublicKey == "" {
		t.Fatal("provider received root credentials or missing ordinary-owner setup")
	}
	host, err := repos.Hosts.GetByID(context.Background(), created.HostID)
	if err != nil {
		t.Fatal(err)
	}
	if host.SetupMode != domain.HostSetupProviderRootless || host.SSHUser != "pcops" || host.SSHPassword != "" || host.SSHKey == "" || host.ProviderBootstrap == nil || host.ConfigureSSH {
		t.Fatal("provider host not snapshotted with ordinary-owner credentials")
	}
	task := getTask(t, base, created.TaskID)
	for _, key := range []string{"ssh_key", "password", "token"} {
		if _, exists := task.Payload[key]; exists {
			t.Fatalf("task duplicates secret: %s", key)
		}
	}
	// A partial result must persist before a retry; the environment is no
	// longer consulted for the snapshotted key or installation manifest.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		host, err = repos.Hosts.GetByID(context.Background(), created.HostID)
		if err != nil {
			t.Fatal(err)
		}
		if host.ProviderHostID == "fixture-partial-42" && host.Status == domain.HostStatusError && getTask(t, base, created.TaskID).Status == domain.TaskStatusPending {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if host.ProviderHostID != "fixture-partial-42" {
		t.Fatal("partial provider identity was lost")
	}
	originalKey := host.SSHKey
	originalTask := getTask(t, base, created.TaskID)
	originalTask.Status = domain.TaskStatusFailed
	if err = repos.Tasks.Save(context.Background(), originalTask); err != nil {
		t.Fatal(err)
	}
	t.Setenv("POCKETCARGO_PROVIDER_BOOTSTRAP_MANIFEST", "")
	doJSONAuth(t, http.MethodPost, base+"/api/vps/"+created.VPSID+"/retry-attach", user.Token, map[string]any{"tools_image": "sha256:" + strings.Repeat("b", 64)}, http.StatusBadRequest, nil)
	doJSONAuth(t, http.MethodPost, base+"/api/vps/"+created.VPSID+"/retry-attach", user.Token, map[string]any{}, http.StatusAccepted, nil)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		provider.mu.Lock()
		calls = len(provider.calls)
		provider.mu.Unlock()
		if calls >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	provider.mu.Lock()
	inputs = append([]appkit.HostProvisionInput(nil), provider.calls...)
	provider.mu.Unlock()
	if len(inputs) < 2 || inputs[1].ProviderHostID != "fixture-partial-42" || inputs[1].SSHPublicKey != inputs[0].SSHPublicKey {
		t.Fatal("retry rotated the owner key or lost existing provider identity")
	}
	host, err = repos.Hosts.GetByID(context.Background(), created.HostID)
	if err != nil || host.SSHKey != originalKey {
		t.Fatal("retry changed saved owner key")
	}
	t.Log("PASS partial provider identity persists; explicit retry reuses resource/key/manifest and rejects tools drift")
	if host.ProviderBootstrap.Binary.Path == "" {
		t.Fatal("saved bootstrap manifest depends on current environment")
	}
}
