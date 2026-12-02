package appkit

import (
	"context"
	"fmt"
)

// HostProvisionInput describes a request to provision or resume a host on a
// cloud provider. The provider dispatch hook constructs an Input from
// host metadata and installation credentials, then calls the registered
// HostProvisioner.
type HostProvisionInput struct {
	// Provider is the registered provisioner name (e.g. "digitalocean").
	Provider string
	// HostID is PocketCargo's stable ID for the host being provisioned. A
	// provider may use it to make create retries idempotent.
	HostID string
	// ProviderHostID identifies a provider resource created by an earlier
	// attempt. Provisioners should resume readiness checks for this resource
	// instead of creating another one.
	ProviderHostID string
	// Region is the provider-specific region/datacenter identifier.
	Region string
	// Size is the provider-specific instance type / size slug.
	Size string
	// Name is the requested hostname / droplet name (provider-visible).
	Name string
	// UserData optionally provides first-boot initialization prepared by the
	// installation. It must contain no controller private key or API token.
	UserData string
	// SSHPublicKey is the public key for the bootstrap/runtime account.
	// Its target account is determined by the provisioner's initialization.
	SSHPublicKey string
	// Credentials carries the provider API token / secret used to
	// authenticate the Provision call. Resolved by the provider dispatch
	// hook; never returned to API clients.
	Credentials map[string]string
}

// HostProvisionResult identifies the provider resource and, once ready, its
// IP. A provisioner should include ProviderHostID in partial results when a
// resource was created but readiness checks failed, so retries can resume
// without creating another resource.
type HostProvisionResult struct {
	ProviderHostID string
	IP             string
	Region         string
}

// HostProvisioner is the contract for a cloud provider implementation.
//
// Implementations should be idempotent within reason: retries for the same
// PocketCargo HostID or ProviderHostID should resume the existing resource
// instead of creating another one.
type HostProvisioner interface {
	// Name returns the stable identifier matching the host record's
	// `provider` field, e.g. "digitalocean".
	Name() string
	// Provision creates a VM or resumes readiness checks for an existing VM,
	// then returns its IP + ProviderHostID when ready. Should be safe to retry
	// on transient errors.
	Provision(ctx context.Context, in HostProvisionInput) (HostProvisionResult, error)
	// Destroy tears down a previously-created VM. Called by the
	// host-delete flow when the host carries a provider + provider_host_id.
	Destroy(ctx context.Context, providerHostID string, credentials map[string]string) error
}

// HostProvisionerRegistry is the read side of the provisioner registry,
// suitable for handing to a task handler that needs to dispatch by
// provider name without holding the full *Builder.
type HostProvisionerRegistry interface {
	HostProvisioner(name string) (HostProvisioner, bool)
}

// RegisterHostProvisioner adds a provisioner to the builder. Registering
// a second provisioner with the same Name overwrites the first (caller's
// responsibility to make sure modules don't clash). A nil or empty-named
// provisioner is ignored.
func (b *Builder) RegisterHostProvisioner(p HostProvisioner) {
	if p == nil {
		return
	}
	name := p.Name()
	if name == "" {
		return
	}
	b.provMu.Lock()
	if b.provisioners == nil {
		b.provisioners = map[string]HostProvisioner{}
	}
	b.provisioners[name] = p
	b.provMu.Unlock()
}

// HostProvisioner returns the provisioner registered under name. The
// boolean false return covers both "no provisioner registered" and
// "empty name" — callers should treat absence as "skip provider step,
// fall back to SSH-bootstrap an existing host."
func (b *Builder) HostProvisioner(name string) (HostProvisioner, bool) {
	if name == "" {
		return nil, false
	}
	b.provMu.RLock()
	p, ok := b.provisioners[name]
	b.provMu.RUnlock()
	return p, ok
}

// HostProvisionerNames returns the registered provisioner names in
// sorted-ish (map iteration) order. Diagnostic / introspection helper;
// not for routing.
func (b *Builder) HostProvisionerNames() []string {
	b.provMu.RLock()
	defer b.provMu.RUnlock()
	names := make([]string, 0, len(b.provisioners))
	for name := range b.provisioners {
		names = append(names, name)
	}
	return names
}

// Compile-time assertion: *Builder satisfies HostProvisionerRegistry.
var _ HostProvisionerRegistry = (*Builder)(nil)

// ErrProvisionerNotFound is returned by helpers that require a
// provisioner to exist for the given name.
var ErrProvisionerNotFound = fmt.Errorf("appkit: host provisioner not registered")

// HostPreBootstrapHook is invoked by the provision_host task handler
// before it runs the standard SSH/local bootstrap step. Providers use
// this to inject work that has to happen *before* the host is reachable
// via SSH — most notably, calling out to a cloud provider's API to
// create the VM and write the resulting IP back to the host record so
// the SSH bootstrap path that follows has something to connect to.
//
// Hooks receive only the host ID; the typical implementation does:
//
//  1. Fetch the host record via the PocketBase app (acquired through
//     the builder's value store, e.g. builder.SetValue("pb.app", pb)).
//  2. Inspect the record's `provider`, `provider_host_id`, and `region` fields.
//  3. If the row asks for provider-managed provisioning, look up the
//     matching HostProvisioner via builder.HostProvisioner(name) and
//     call Provision.
//  4. Write the returned IP and ProviderHostID back to the record and
//     save.
//
// Hooks run in registration order. If any hook returns a non-nil error
// the task handler marks the host as `error`, persists the message,
// and aborts the bootstrap. Hooks should be idempotent — the standard
// task retry path may re-invoke them on the same host record.
type HostPreBootstrapHook func(ctx context.Context, hostID string) error

// HostPreBootstrapHookSource is the read side of the hook list. Task
// handlers consume only this interface so they can be wired with any
// implementation in tests.
type HostPreBootstrapHookSource interface {
	HostPreBootstrapHooks() []HostPreBootstrapHook
}

type namedHostPreBootstrapHook struct {
	name string
	fn   HostPreBootstrapHook
}

// RegisterHostPreBootstrapHook adds a hook that runs before core's
// provision_host SSH/local bootstrap. Hooks fire in registration order.
// Nil hooks and empty names are silently ignored.
func (b *Builder) RegisterHostPreBootstrapHook(name string, hook HostPreBootstrapHook) {
	if hook == nil || name == "" {
		return
	}
	b.provMu.Lock()
	b.preBootstrapHooks = append(b.preBootstrapHooks, namedHostPreBootstrapHook{name: name, fn: hook})
	b.provMu.Unlock()
}

// HostPreBootstrapHooks returns the registered hook functions in the
// order they were registered. Safe to call from any goroutine.
func (b *Builder) HostPreBootstrapHooks() []HostPreBootstrapHook {
	b.provMu.RLock()
	defer b.provMu.RUnlock()
	out := make([]HostPreBootstrapHook, 0, len(b.preBootstrapHooks))
	for _, h := range b.preBootstrapHooks {
		out = append(out, h.fn)
	}
	return out
}

// Compile-time assertion: *Builder satisfies HostPreBootstrapHookSource.
var _ HostPreBootstrapHookSource = (*Builder)(nil)

// HostPreDestroyHook is the symmetric counterpart to HostPreBootstrapHook:
// invoked by core's destroy_group task handler before it marks the host
// as deleted. Editions use this to tear down work that bootstrap created
// upstream of the SSH session — most importantly, calling the cloud
// provider's API to delete the VM so the operator isn't billed for an
// abandoned droplet.
//
// A returned error aborts the destroy step; the task handler leaves the
// host in `deleting` state and lets the task executor's retry policy
// re-fire the hook. Hooks must therefore be idempotent — a droplet that
// has already been deleted should return nil, not 404.
type HostPreDestroyHook func(ctx context.Context, hostID string) error

// HostPreDestroyHookSource is the read side of the destroy-hook list.
// Task handlers consume only this interface so they can be wired with
// any implementation in tests.
type HostPreDestroyHookSource interface {
	HostPreDestroyHooks() []HostPreDestroyHook
}

type namedHostPreDestroyHook struct {
	name string
	fn   HostPreDestroyHook
}

// RegisterHostPreDestroyHook adds a hook that runs before core's
// destroy_group handler marks the host as deleted. Hooks fire in
// registration order. Nil hooks and empty names are silently ignored.
func (b *Builder) RegisterHostPreDestroyHook(name string, hook HostPreDestroyHook) {
	if hook == nil || name == "" {
		return
	}
	b.provMu.Lock()
	b.preDestroyHooks = append(b.preDestroyHooks, namedHostPreDestroyHook{name: name, fn: hook})
	b.provMu.Unlock()
}

// HostPreDestroyHooks returns the registered destroy hooks in the order
// they were registered. Safe to call from any goroutine.
func (b *Builder) HostPreDestroyHooks() []HostPreDestroyHook {
	b.provMu.RLock()
	defer b.provMu.RUnlock()
	out := make([]HostPreDestroyHook, 0, len(b.preDestroyHooks))
	for _, h := range b.preDestroyHooks {
		out = append(out, h.fn)
	}
	return out
}

// Compile-time assertion: *Builder satisfies HostPreDestroyHookSource.
var _ HostPreDestroyHookSource = (*Builder)(nil)
