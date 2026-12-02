package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/agentexec"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
)

// Opt-in: claims the prepared dedicated owner's default PocketCargo directories.
// Never point this at an account used by an existing installation.
func TestRootlessHostAttachment(t *testing.T) {
	mode := os.Getenv("PC_ATTACH_TEST_MODE")
	if mode != "local" && mode != "ssh" {
		t.Skip("dedicated prepared account required")
	}
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "http://127.0.0.1:1")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "isolated-attach-fixture-secret")
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "false")
	base, shutdown := startTestApp(t)
	defer shutdown()
	user := registerAndLogin(t, base, "rootless-attach")
	input := map[string]any{"name": "isolated-attach", "access_mode": mode}
	if mode == "ssh" {
		key, err := os.ReadFile(os.Getenv("PC_ATTACH_TEST_KEY"))
		if err != nil {
			t.Fatal(err)
		}
		input["ssh_key"] = string(key)
		input["ssh_user"] = os.Getenv("PC_ATTACH_TEST_USER")
		input["ip"] = os.Getenv("PC_ATTACH_TEST_ADDRESS")
		port, err := strconv.Atoi(os.Getenv("PC_ATTACH_TEST_PORT"))
		if err != nil || port < 1 || port > 65535 {
			t.Fatal("PC_ATTACH_TEST_PORT must be a valid SSH port")
		}
		input["ssh_port"] = port
		input["ssh_host_key_fingerprint"] = os.Getenv("PC_ATTACH_TEST_FINGERPRINT")
	}
	request := func(path string, body any, status int, out any) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", user.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != status {
			t.Fatalf("%s: status %d, expected %d: %s", path, resp.StatusCode, status, data)
		}
		if out != nil {
			if err = json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var report hostruntime.Report
	request("/api/vps/attach/doctor", input, http.StatusOK, &report)
	if !report.RuntimeAvailable || report.Profile == nil || report.Profile.ToolsImage == "" {
		t.Fatal("prepared runtime/manifest is not ready")
	}
	if mode == "ssh" && report.Fingerprint != input["ssh_host_key_fingerprint"] {
		t.Fatal("fingerprint changed")
	}
	if os.Getenv("PC_ATTACH_TEST_FAILURE") == "1" {
		input["tools_image"] = "sha256:" + strings.Repeat("0", 64)
	}
	var created vpsCreateResponse
	request("/api/vps/attach", input, http.StatusCreated, &created)
	repos := testRepos(t, base)
	defer func() {
		host, err := repos.Hosts.GetByID(context.Background(), created.HostID)
		if err == nil && host.RuntimeProfile != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			if err = agentexec.Uninstall(ctx, host); err != nil {
				t.Errorf("cleanup agent: %v", err)
			}
		}
	}()
	wait := func(id string) {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			task := getTask(t, base, id)
			if task.Status == domain.TaskStatusSucceeded {
				return
			}
			if task.Status == domain.TaskStatusFailed {
				t.Fatalf("attachment task failed: %s", task.ErrorMessage)
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatal("attachment task timeout")
	}
	if os.Getenv("PC_ATTACH_TEST_FAILURE") == "1" {
		request("/api/vps/"+created.VPSID+"/retry-attach", map[string]any{}, http.StatusConflict, nil)
		deadline := time.Now().Add(3 * time.Minute)
		for time.Now().Before(deadline) {
			if getTask(t, base, created.TaskID).Status == domain.TaskStatusFailed {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if getTask(t, base, created.TaskID).Status != domain.TaskStatusFailed {
			t.Fatal("missing tools image did not fail attachment")
		}
		failedHost, err := repos.Hosts.GetByID(context.Background(), created.HostID)
		if err != nil || failedHost.Status != domain.HostStatusError {
			t.Fatal("failed attachment must not be running")
		}
		var retried struct {
			TaskID string `json:"task_id"`
		}
		request("/api/vps/"+created.VPSID+"/retry-attach", map[string]any{"tools_image": report.Profile.ToolsImage}, http.StatusAccepted, &retried)
		created.TaskID = retried.TaskID
		t.Log("PASS failed image stays error; concurrent retry rejected; explicit repair queued")
	}
	wait(created.TaskID)
	host, err := repos.Hosts.GetByID(context.Background(), created.HostID)
	if err != nil {
		t.Fatal(err)
	}
	if host.Status != domain.HostStatusRunning || host.RuntimeProfile == nil || host.RuntimeProfile.Kind != "rootless" || host.SSHPassword != "" || host.ConfigureSSH {
		t.Fatal("host not attached as rootless")
	}
	if mode == "local" {
		foreign := *host
		foreign.ID = "foreignfixture1"
		if err = agentexec.Install(context.Background(), &foreign, corecfg.LoadBackupRuntime()); err == nil {
			t.Fatal("second controller overwrote the runtime binding")
		}
		if err = agentexec.Uninstall(context.Background(), &foreign); err != nil {
			t.Fatalf("discard rejected attachment: %v", err)
		}
		runner, err := hostruntime.New(host)
		if err != nil {
			t.Fatal(err)
		}
		result, err := runner.Docker(context.Background(), "ps", "--filter", "label=pc.host_id="+host.ID, "--format", "{{.Names}}")
		if err != nil || len(bytes.TrimSpace(result.Stdout)) == 0 {
			t.Fatal("discarding rejected attachment affected the owning agent")
		}
	}
	task := getTask(t, base, created.TaskID)
	for _, field := range []string{"ssh_key", "password"} {
		if _, ok := task.Payload[field]; ok {
			t.Fatalf("task duplicates credential: %s", field)
		}
	}
	request("/api/vps/attach", input, http.StatusConflict, nil)
	request("/api/vps/"+created.VPSID+"/retry-attach", map[string]any{}, http.StatusConflict, nil)
	doJSONAuth(t, http.MethodDelete, base+"/api/vps/"+created.VPSID, user.Token, nil, http.StatusOK, nil)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		host, err = repos.Hosts.GetByID(context.Background(), created.HostID)
		if err != nil {
			t.Fatal(err)
		}
		if host.Status == domain.HostStatusDeleted {
			runner, err := hostruntime.New(host)
			if err != nil {
				t.Fatal(err)
			}
			p := host.RuntimeProfile
			_, err = runner.Run(context.Background(), hostruntime.Command{Program: "/bin/sh", Args: []string{"-c", `test -f "$1/runtime.json" && test ! -e "$1/host-binding" && test ! -e "$1/config.json"`, "pc-detach-check", p.ConfigRoot}})
			if err != nil {
				t.Fatal("detach must retain manifest and remove agent secrets/binding")
			}
			t.Log("rootless doctor, manifest discovery, agent acknowledgement, duplicate rejection, secret-free task and detach passed")
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("detach did not complete")
}
