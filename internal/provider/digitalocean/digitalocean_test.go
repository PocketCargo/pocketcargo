package digitalocean

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
)

func TestRootlessUserDataCreateReconcileAndDestroy(t *testing.T) {
	var creates atomic.Int32
	var deleted atomic.Bool
	const userData = "#cloud-config\nssh_pwauth: false\ndisable_root: true\nruncmd:\n - echo fixture\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/droplets":
			if r.URL.Query().Get("tag_name") != "pocketcargo-host-hostfixture" {
				t.Error("missing host identity tag")
			}
			if creates.Load() == 0 || deleted.Load() {
				w.Write([]byte(`{"droplets":[]}`))
			} else {
				w.Write([]byte(`{"droplets":[{"id":42}]}`))
			}
		case r.Method == "POST" && r.URL.Path == "/droplets":
			creates.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["user_data"] != userData {
				t.Error("rootless user data replaced by password bootstrap")
			}
			// Simulate an accepted create whose response was lost; tag reconciliation
			// must recover the same resource instead of creating a second droplet.
			w.WriteHeader(500)
			w.Write([]byte(`{"message":"lost create response"}`))
		case r.Method == "GET" && r.URL.Path == "/droplets/42":
			w.Write([]byte(`{"droplet":{"id":42,"status":"active","networks":{"v4":[{"type":"public","ip_address":"203.0.113.42"}]}}}`))
		case r.Method == "DELETE" && r.URL.Path == "/droplets/42":
			if deleted.Swap(true) {
				w.WriteHeader(404)
			} else {
				w.WriteHeader(204)
			}
		default:
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p := &Provisioner{APIBase: server.URL, Client: server.Client(), PollWait: time.Millisecond, PollMax: time.Second}
	input := appkit.HostProvisionInput{HostID: "hostfixture", Name: "fixture", UserData: userData, Credentials: map[string]string{"token": "test-token"}}
	for attempt := 0; attempt < 2; attempt++ {
		result, err := p.Provision(context.Background(), input)
		if err != nil {
			t.Fatal(err)
		}
		if result.ProviderHostID != "42" || result.IP != "203.0.113.42" {
			t.Fatalf("incomplete result: %+v", result)
		}
	}
	if creates.Load() != 1 {
		t.Fatalf("created %d droplets", creates.Load())
	}
	id, err := p.FindHost(context.Background(), "hostfixture", input.Credentials)
	if err != nil || id != "42" {
		t.Fatalf("reconcile deletion: %s %v", id, err)
	}
	for i := 0; i < 2; i++ {
		if err := p.Destroy(context.Background(), id, input.Credentials); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadinessFailureReturnsResourceIDForResume(t *testing.T) {
	var ready atomic.Bool
	var creates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			creates.Add(1)
			w.Write([]byte(`{"droplet":{"id":52}}`))
		case r.URL.Path == "/droplets/52":
			if ready.Load() {
				w.Write([]byte(`{"droplet":{"status":"active","networks":{"v4":[{"type":"public","ip_address":"203.0.113.52"}]}}}`))
			} else {
				w.Write([]byte(`{"droplet":{"status":"new"}}`))
			}
		default:
			w.Write([]byte(`{"droplets":[]}`))
		}
	}))
	defer server.Close()
	p := &Provisioner{APIBase: server.URL, Client: server.Client(), PollWait: time.Millisecond, PollMax: 10 * time.Millisecond}
	input := appkit.HostProvisionInput{Name: "fixture", UserData: "#cloud-config\n", Credentials: map[string]string{"token": "fixture"}}
	partial, err := p.Provision(context.Background(), input)
	if err == nil || partial.ProviderHostID != "52" {
		t.Fatalf("lost paid resource identity: %+v %v", partial, err)
	}
	ready.Store(true)
	input.ProviderHostID = partial.ProviderHostID
	result, err := p.Provision(context.Background(), input)
	if err != nil || result.IP == "" || creates.Load() != 1 {
		t.Fatalf("resume created another resource: %+v %v", result, err)
	}
}
