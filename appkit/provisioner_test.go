package appkit

import (
	"context"
	"errors"
	"sync"
	"testing"
)

type mockProvisioner struct {
	name           string
	provisionCalls int
	destroyCalls   int
	lastInput      HostProvisionInput
	provisionErr   error
}

func (m *mockProvisioner) Name() string { return m.name }

func (m *mockProvisioner) Provision(ctx context.Context, in HostProvisionInput) (HostProvisionResult, error) {
	m.provisionCalls++
	m.lastInput = in
	if m.provisionErr != nil {
		return HostProvisionResult{}, m.provisionErr
	}
	return HostProvisionResult{
		ProviderHostID: "fake-droplet-" + m.name,
		IP:             "203.0.113.42",
		Region:         in.Region,
	}, nil
}

func (m *mockProvisioner) Destroy(ctx context.Context, providerHostID string, credentials map[string]string) error {
	m.destroyCalls++
	return nil
}

func TestRegisterAndLookupHostProvisioner(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})

	if _, ok := b.HostProvisioner("digitalocean"); ok {
		t.Fatalf("expected no provisioner registered initially")
	}

	do := &mockProvisioner{name: "digitalocean"}
	b.RegisterHostProvisioner(do)

	got, ok := b.HostProvisioner("digitalocean")
	if !ok {
		t.Fatalf("expected provisioner to be registered")
	}
	if got != do {
		t.Fatalf("expected lookup to return the same instance")
	}
}

func TestHostProvisionerEmptyAndNilAreIgnored(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	b.RegisterHostProvisioner(nil)
	b.RegisterHostProvisioner(&mockProvisioner{name: ""})

	if _, ok := b.HostProvisioner(""); ok {
		t.Fatalf("empty-name lookup must never report ok")
	}
	if len(b.HostProvisionerNames()) != 0 {
		t.Fatalf("expected no provisioners registered")
	}
}

func TestRegisterHostProvisionerOverwrite(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})

	first := &mockProvisioner{name: "do"}
	second := &mockProvisioner{name: "do"}
	b.RegisterHostProvisioner(first)
	b.RegisterHostProvisioner(second)

	got, _ := b.HostProvisioner("do")
	if got != second {
		t.Fatalf("expected second registration to overwrite first")
	}
}

func TestHostProvisionerProvisionFlowsThrough(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	p := &mockProvisioner{name: "do"}
	b.RegisterHostProvisioner(p)

	got, ok := b.HostProvisioner("do")
	if !ok {
		t.Fatalf("expected lookup to succeed")
	}

	result, err := got.Provision(context.Background(), HostProvisionInput{
		Provider: "do",
		Region:   "sgp1",
		Size:     "s-1vcpu-1gb",
		Name:     "pro-host-1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IP != "203.0.113.42" {
		t.Fatalf("unexpected IP: %q", result.IP)
	}
	if p.lastInput.Region != "sgp1" {
		t.Fatalf("input.Region wasn't passed through")
	}
	if p.provisionCalls != 1 {
		t.Fatalf("expected 1 provision call, got %d", p.provisionCalls)
	}
}

func TestHostProvisionerProvisionPropagatesError(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	p := &mockProvisioner{name: "do", provisionErr: errors.New("rate limited")}
	b.RegisterHostProvisioner(p)

	got, _ := b.HostProvisioner("do")
	_, err := got.Provision(context.Background(), HostProvisionInput{Provider: "do"})
	if err == nil || err.Error() != "rate limited" {
		t.Fatalf("expected propagated error, got %v", err)
	}
}

func TestHostProvisionerConcurrentRegisterLookup(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	const writers = 4
	const readers = 16
	const iterations = 500

	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				b.RegisterHostProvisioner(&mockProvisioner{name: "do"})
			}
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_, _ = b.HostProvisioner("do")
				_ = b.HostProvisionerNames()
			}
		}()
	}
	wg.Wait()
	// Test passes if -race doesn't fire.
}

func TestHostProvisionerRegistryInterfaceSatisfiedByBuilder(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	b.RegisterHostProvisioner(&mockProvisioner{name: "do"})

	// Confirm the public interface is the documented one — pro will
	// often hand its handler just the registry, not the whole builder.
	var reg HostProvisionerRegistry = b
	if _, ok := reg.HostProvisioner("do"); !ok {
		t.Fatalf("registry view didn't see the registered provisioner")
	}
}

func TestHostPreBootstrapHooksOrderAndFiltering(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})

	var calls []string
	b.RegisterHostPreBootstrapHook("first", func(_ context.Context, hostID string) error {
		calls = append(calls, "first:"+hostID)
		return nil
	})
	// Nil hooks and empty names are no-ops.
	b.RegisterHostPreBootstrapHook("nil-hook", nil)
	b.RegisterHostPreBootstrapHook("", func(_ context.Context, hostID string) error {
		calls = append(calls, "anon")
		return nil
	})
	b.RegisterHostPreBootstrapHook("second", func(_ context.Context, hostID string) error {
		calls = append(calls, "second:"+hostID)
		return nil
	})

	hooks := b.HostPreBootstrapHooks()
	if len(hooks) != 2 {
		t.Fatalf("expected 2 valid hooks, got %d (calls so far: %v)", len(hooks), calls)
	}
	for _, h := range hooks {
		if err := h(context.Background(), "host-abc"); err != nil {
			t.Fatalf("hook returned unexpected error: %v", err)
		}
	}
	if len(calls) != 2 || calls[0] != "first:host-abc" || calls[1] != "second:host-abc" {
		t.Fatalf("hooks didn't run in registration order: %v", calls)
	}
}

func TestHostPreBootstrapHookSourceInterfaceSatisfiedByBuilder(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	b.RegisterHostPreBootstrapHook("h", func(context.Context, string) error { return nil })
	var src HostPreBootstrapHookSource = b
	if len(src.HostPreBootstrapHooks()) != 1 {
		t.Fatalf("expected the hook to be visible through the source interface")
	}
}
