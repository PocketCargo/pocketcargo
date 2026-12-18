<script lang="ts">
  import { onMount } from 'svelte';
  import { createVPS, bootstrapVPS, fetchSettingsConfig, isAuthInitialized, isLoggedIn } from '$lib/api';
  import { capabilities } from '$lib/stores/capabilities';
  import { defaultVPSProvider, vpsProviderConfigs, type VPSProviderConfig, type VPSProviderOption } from '$lib/config/vps-providers';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Badge } from '$lib/components/ui/badge';
  import { Cloud, Lock, Server, Waypoints } from 'lucide-svelte';

  type CreateMode = 'bootstrap' | 'local' | 'provider';
  type BootstrapAuth = 'password' | 'key';

  let name = $state('');
  let createMode = $state<CreateMode>('bootstrap');
  let ip = $state('');
  let sshPort = $state('22');
  let sshKey = $state('');
  let expectedFingerprint = $state('');
  let bootstrapUser = $state('root');
  let bootstrapAuth = $state<BootstrapAuth>('password');
  let bootstrapPassword = $state('');
  let rotateCredentials = $state(true);

  function bootstrapInput(local: boolean) {
    return {
      name: name.trim(),
      ip: local ? '' : ip.trim(),
      ssh_user: bootstrapUser.trim(),
      ssh_port: Number(sshPort || '22'),
      ssh_key: bootstrapAuth === 'key' ? sshKey : '',
      password: bootstrapAuth === 'password' ? bootstrapPassword : '',
      ssh_host_key_fingerprint: expectedFingerprint.trim(),
      rotate_credentials: rotateCredentials,
      local
    };
  }
  let providerConfigs = $state<VPSProviderConfig[]>([...vpsProviderConfigs]);
  let provider = $state(defaultVPSProvider.value);
  let region = $state(defaultVPSProvider.defaultRegion);
  let providerSize = $state(defaultVPSProvider.defaultSize);
  const providerConfig = $derived(providerConfigs.find((config) => config.value === provider) ?? defaultVPSProvider);
  let loading = $state(false);
  let error = $state('');

  onMount(async () => {
    if (!isAuthInitialized()) {
      await new Promise((resolve) => setTimeout(resolve, 80));
    }
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }
    await loadProviderSettings();
  });

  function parseProviderOptions(raw: string | undefined, fallback: readonly VPSProviderOption[]): VPSProviderOption[] {
    const lines = (raw ?? '')
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
    const options: VPSProviderOption[] = [];
    for (const line of lines) {
      const separator = line.indexOf('|');
      const value = (separator >= 0 ? line.slice(0, separator) : line).trim();
      const label = (separator >= 0 ? line.slice(separator + 1) : line).trim() || value;
      if (!value || options.some((option) => option.value === value)) continue;
      options.push({ value, label });
    }
    return options.length > 0 ? options : [...fallback];
  }

  async function loadProviderSettings() {
    try {
      const data = await fetchSettingsConfig();
      const values = new Map(data.items.map((item) => [item.key, item.secret ? '' : (item.value ?? '')]));
      const doConfig = vpsProviderConfigs.find((config) => config.value === 'digitalocean');
      if (!doConfig) return;
      const regions = parseProviderOptions(values.get('provider.digitalocean.regions'), doConfig.regions);
      const sizes = parseProviderOptions(values.get('provider.digitalocean.sizes'), doConfig.sizes);
      const requestedRegion = (values.get('provider.digitalocean.default_region') ?? '').trim();
      const requestedSize = (values.get('provider.digitalocean.default_size') ?? '').trim();
      const defaultRegion = regions.some((option) => option.value === requestedRegion) ? requestedRegion : regions[0].value;
      const defaultSize = sizes.some((option) => option.value === requestedSize) ? requestedSize : sizes[0].value;
      const updated: VPSProviderConfig = { ...doConfig, regions, sizes, defaultRegion, defaultSize };
      providerConfigs = providerConfigs.map((config) => (config.value === updated.value ? updated : config));
      if (provider === updated.value) {
        region = updated.defaultRegion;
        providerSize = updated.defaultSize;
      }
    } catch {
      // Keep the built-in presets if settings cannot be loaded.
    }
  }

  function handleProviderChange(event: Event) {
    const value = (event.currentTarget as HTMLSelectElement).value;
    const config = providerConfigs.find((item) => item.value === value);
    if (!config) return;
    provider = config.value;
    region = config.defaultRegion;
    providerSize = config.defaultSize;
  }

  async function handleSubmit(event: Event) {
    event.preventDefault();
    error = '';

    const trimmedName = name.trim();
    if (!trimmedName) {
      error = 'Name is required';
      return;
    }
    const providerMode = createMode === 'provider' && $capabilities.provider_host_create;
    if (providerMode) {
      if (!providerConfigs.some((config) => config.value === provider)) {
        error = 'Provider is required';
        return;
      }
      if (!providerConfig.regions.some((option) => option.value === region)) {
        error = 'Select a region';
        return;
      }
      if (!providerConfig.sizes.some((option) => option.value === providerSize)) {
        error = 'Select a size';
        return;
      }
    } else {
      if (!bootstrapUser.trim()) { error = 'Initial administrator SSH user is required'; return; }
      if (!ip.trim() && createMode === 'bootstrap') { error = 'SSH address is required'; return; }
      if (!Number(sshPort) || Number(sshPort) < 1 || Number(sshPort) > 65535) { error = 'Valid SSH port is required'; return; }
      if (bootstrapAuth === 'password' && !bootstrapPassword) { error = 'Initial administrator password is required'; return; }
      if (bootstrapAuth === 'key' && !sshKey.trim()) { error = 'Initial administrator private key is required'; return; }
    }

    loading = true;
    try {
      const result = providerMode
        ? await createVPS({ name: trimmedName, access_mode: 'ssh', provider, region, provider_size: providerSize })
        : await bootstrapVPS(bootstrapInput(createMode === 'local'));
      window.location.href = `/vps/${result.vps_id}`;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to create VPS';
    } finally {
      loading = false;
    }
  }
</script>

<div class="mx-auto flex w-full max-w-6xl flex-col gap-6" data-testid="vps-create-page">
  <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
    <div class="space-y-3">
      <Badge variant="outline" class="border-sky-200 bg-sky-50 text-sky-700">Hosts</Badge>
      <div>
        <h1 class="text-3xl font-semibold tracking-tight" data-testid="vps-create-heading">Add host</h1>
        <p class="text-muted-foreground mt-1 max-w-2xl text-sm">
          {#if $capabilities.multi_host}
            Initialize a new server, prepare this machine, or provision one through a cloud provider.
          {:else}
            Initialize a new server or prepare this machine.
          {/if}
        </p>
      </div>
    </div>

    <Button variant="outline" href="/vps">
      <Waypoints class="size-4 rotate-180" />
      Back to VPS
    </Button>
  </section>

  {#if error}
    <Alert variant="destructive" data-testid="vps-create-error">
      <AlertTitle>Failed to create VPS</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  <div class="grid gap-6 xl:grid-cols-[minmax(0,1.6fr)_minmax(320px,1fr)]">
    <Card.Root>
      <Card.Header>
        <Card.Title>VPS configuration</Card.Title>
        <Card.Description>
          {#if $capabilities.provider_host_create}
            Initialize a server or prepare this machine, or provision one through a cloud provider.
          {:else}
            Initialize a server or prepare this machine.
          {/if}
        </Card.Description>
      </Card.Header>
      <Card.Content>
        <form class="space-y-5" onsubmit={handleSubmit} data-testid="vps-create-form">
          <div class="space-y-2">
            <Label for="vps-name">Name</Label>
            <Input id="vps-name" bind:value={name} placeholder="my-vps" required data-testid="vps-create-name" />
          </div>

          <div class="space-y-3">
            <Label>Create mode</Label>
            <div class="grid gap-3 md:grid-cols-2">
              <label class="flex cursor-pointer items-start gap-3 rounded-xl border bg-background px-3 py-3 text-sm">
                <input type="radio" bind:group={createMode} value="bootstrap" class="mt-0.5" data-testid="vps-create-mode-bootstrap" />
                <span>
                  <span class="block font-medium">Initialize a new server</span>
                  <span class="text-muted-foreground block text-xs">PC prepares the Rootless runtime and attaches it. Use its initial password or private key.</span>
                </span>
              </label>
              {#if $capabilities.local_host}
                <label class="flex cursor-pointer items-start gap-3 rounded-xl border bg-background px-3 py-3 text-sm">
                  <input type="radio" bind:group={createMode} value="local" class="mt-0.5" data-testid="vps-create-mode-local" />
                  <span>
                    <span class="block font-medium">Prepare this machine</span>
                    <span class="text-muted-foreground block text-xs">Create a separate pcops runtime on this VPS. Requires a local administrator login.</span>
                  </span>
                </label>
              {/if}
              {#if $capabilities.provider_host_create}
                <label class="flex cursor-pointer items-start gap-3 rounded-xl border bg-background px-3 py-3 text-sm">
                  <input type="radio" bind:group={createMode} value="provider" class="mt-0.5" data-testid="vps-create-mode-provider" />
                  <span>
                    <span class="block font-medium">Provision via cloud provider</span>
                    <span class="text-muted-foreground block text-xs">Prepares a dedicated Rootless runtime account at first boot.</span>
                  </span>
                </label>
              {/if}
            </div>
          </div>

          {#if $capabilities.provider_host_create && createMode === 'provider'}
            <div class="space-y-4 rounded-2xl border border-sky-200 bg-sky-50/50 p-4">
              <div class="grid gap-4 md:grid-cols-2">
                <div class="space-y-2">
                  <Label for="vps-provider">Provider</Label>
                  <select
                    id="vps-provider"
                    value={provider}
                    onchange={handleProviderChange}
                    data-testid="vps-create-provider"
                    class="border-input bg-background ring-offset-background flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
                  >
                    {#each providerConfigs as config (config.value)}
                      <option value={config.value}>{config.label}</option>
                    {/each}
                  </select>
                </div>
                <div class="space-y-2">
                  <Label for="vps-region">Region</Label>
                  <select
                    id="vps-region"
                    bind:value={region}
                    required
                    data-testid="vps-create-region"
                    class="border-input bg-background ring-offset-background flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
                  >
                    {#each providerConfig.regions as option (option.value)}
                      <option value={option.value}>{option.label}</option>
                    {/each}
                  </select>
                </div>
              </div>
              <div class="space-y-2">
                <Label for="vps-provider-size">Size</Label>
                <select
                  id="vps-provider-size"
                  bind:value={providerSize}
                  required
                  data-testid="vps-create-provider-size"
                  class="border-input bg-background ring-offset-background flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
                >
                  {#each providerConfig.sizes as option (option.value)}
                    <option value={option.value}>{option.label}</option>
                  {/each}
                </select>
              </div>
            </div>
          {:else}
            <div class="space-y-4 rounded-2xl border p-4">
              {#if createMode === 'local'}
                <Alert>
                  <AlertTitle>Prepare this machine</AlertTitle>
                  <AlertDescription>
                    This creates a separate <code>pcops</code> runtime on the control-plane server. It requires a local administrator account with passwordless sudo or root access over SSH; the PocketCargo service account itself is not granted sudo.
                  </AlertDescription>
                </Alert>
              {/if}
              {#if createMode === 'bootstrap'}
                <div class="grid gap-4 md:grid-cols-3">
                  <div class="space-y-2 md:col-span-2"><Label for="vps-bootstrap-ip">SSH address</Label><Input id="vps-bootstrap-ip" bind:value={ip} placeholder="203.0.113.10" required data-testid="vps-bootstrap-ip" /></div>
                  <div class="space-y-2"><Label for="vps-bootstrap-port">SSH port</Label><Input id="vps-bootstrap-port" type="number" bind:value={sshPort} min="1" max="65535" data-testid="vps-bootstrap-port" /></div>
                </div>
              {:else}
                <div class="space-y-2"><Label for="vps-local-port">SSH port for the local machine</Label><Input id="vps-local-port" type="number" bind:value={sshPort} min="1" max="65535" data-testid="vps-local-port" /></div>
              {/if}
              <div class="space-y-2">
                <Label for="vps-bootstrap-user">Initial administrator SSH user</Label>
                <Input id="vps-bootstrap-user" bind:value={bootstrapUser} placeholder={createMode === 'local' ? 'e.g. bobo' : 'root or a sudo user'} required data-testid="vps-bootstrap-user" />
                {#if createMode === 'local'}
                  <p class="text-muted-foreground text-xs">Use the account you use for administrative SSH on this machine, not the PocketCargo service account.</p>
                {/if}
              </div>
              <div class="space-y-2">
                <Label for="vps-bootstrap-auth">Initial authentication</Label>
                <select id="vps-bootstrap-auth" bind:value={bootstrapAuth} class="border-input bg-background h-10 w-full rounded-md border px-3 text-sm" data-testid="vps-bootstrap-auth">
                  <option value="password">Password</option>
                  <option value="key">Private key</option>
                </select>
              </div>
              {#if bootstrapAuth === 'password'}
                <div class="space-y-2"><Label for="vps-bootstrap-password">Initial administrator password</Label><Input id="vps-bootstrap-password" type="password" bind:value={bootstrapPassword} autocomplete="new-password" required data-testid="vps-bootstrap-password" /></div>
              {:else}
                <div class="space-y-2">
                  <Label for="vps-bootstrap-key">Initial administrator private key</Label>
                  <textarea id="vps-bootstrap-key" bind:value={sshKey} rows="6" required data-testid="vps-bootstrap-key" class="border-input bg-background w-full rounded-md border px-3 py-2 font-mono text-sm"></textarea>
                </div>
              {/if}
              <div class="space-y-2"><Label for="vps-bootstrap-fingerprint">Expected SSH host fingerprint (optional)</Label><Input id="vps-bootstrap-fingerprint" bind:value={expectedFingerprint} placeholder="SHA256:..." data-testid="vps-bootstrap-fingerprint" /></div>
              <label class="flex items-start gap-2 text-sm">
                <input type="checkbox" bind:checked={rotateCredentials} class="mt-1" data-testid="vps-bootstrap-rotate" />
                <span>Replace the initial password/key with PocketCargo-managed credentials, disable password/root SSH, and store a recovery password for the administrator.</span>
              </label>
              <p class="text-muted-foreground text-sm">
                The PC control plane will run <code>host install</code> and <code>host init</code>, then attach the host. The initial credentials are replaced after successful initialization.
              </p>
            </div>
          {/if}

          <Button type="submit" disabled={loading} data-testid="vps-create-submit">
            {#if loading}
              Creating...
            {:else if createMode === 'provider'}
              Create VPS
            {:else if createMode === 'bootstrap'}
              Initialize and attach
            {:else}
              Prepare and attach
            {/if}
          </Button>
        </form>
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header><Card.Title>Host setup</Card.Title><Card.Description>One-time preparation, then ordinary-user operation.</Card.Description></Card.Header>
      <Card.Content class="space-y-4 text-sm text-muted-foreground">
        <div class="flex gap-3"><Server class="mt-0.5 size-4 shrink-0" /><p>Local preparation creates a separate <code>pcops</code> runtime on this machine. The PocketCargo service account remains unprivileged.</p></div>
        <div class="flex gap-3"><Lock class="mt-0.5 size-4 shrink-0" /><p>The runtime account needs no sudo or membership in the system Docker group. The initial administrator credentials are used only to prepare and attach the host.</p></div>
        {#if $capabilities.provider_host_create}<div class="flex gap-3"><Cloud class="mt-0.5 size-4 shrink-0" /><p>DigitalOcean creation requires an installation bootstrap manifest with verified Linux assets and a pinned tools image.</p></div>{/if}
      </Card.Content>
    </Card.Root>
  </div>
</div>
