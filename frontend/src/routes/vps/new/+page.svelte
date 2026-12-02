<script lang="ts">
  import { onMount } from 'svelte';
  import { createVPS, attachVPS, probeAttachedHost, isAuthInitialized, isLoggedIn, type AccessMode, type HostDoctorReport } from '$lib/api';
  import { capabilities } from '$lib/stores/capabilities';
  import { defaultVPSProvider, vpsProviderConfigs } from '$lib/config/vps-providers';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Badge } from '$lib/components/ui/badge';
  import { Cloud, Lock, Server, Waypoints } from 'lucide-svelte';

  type CreateMode = 'existing' | 'provider';

  let name = $state('');
  let createMode = $state<CreateMode>('existing');
  let accessMode = $state<AccessMode>('ssh');
  let ip = $state('');
  let sshUser = $state('pcops');
  let sshPort = $state('22');
  let sshKey = $state('');
  let toolsImage = $state('');
  let expectedFingerprint = $state('');
  let fingerprintConfirmed = $state(false);
  let doctor = $state<HostDoctorReport | null>(null);
  let checkedSignature = $state('');
  const connectionSignature = $derived(JSON.stringify([accessMode, ip.trim(), sshUser.trim(), sshPort, sshKey, toolsImage.trim(), expectedFingerprint.trim()]));

  function attachmentInput() {
    return {
      name: name.trim(), access_mode: accessMode,
      ip: accessMode === 'ssh' ? ip.trim() : '',
      ssh_user: accessMode === 'ssh' ? sshUser.trim() : '',
      ssh_port: accessMode === 'ssh' ? Number(sshPort || '22') : 0,
      ssh_key: accessMode === 'ssh' ? sshKey : '',
      ssh_host_key_fingerprint: accessMode === 'ssh' ? expectedFingerprint.trim() : '',
      tools_image: toolsImage.trim()
    };
  }

  async function checkHost() {
    const requestedSignature = connectionSignature;
    loading = true; error = ''; doctor = null; fingerprintConfirmed = false;
    try {
      const result = await probeAttachedHost(attachmentInput());
      if (connectionSignature !== requestedSignature) { error = 'Connection settings changed. Check the host again.'; return; }
      if (!toolsImage.trim() && result.profile?.tools_image) toolsImage = result.profile.tools_image;
      doctor = result; checkedSignature = connectionSignature;
    } catch (err) { error = err instanceof Error ? err.message : 'Host check failed'; }
    finally { loading = false; }
  }
  let provider = $state(defaultVPSProvider.value);
  let region = $state(defaultVPSProvider.defaultRegion);
  let providerSize = $state(defaultVPSProvider.defaultSize);
  const providerConfig = $derived(vpsProviderConfigs.find((config) => config.value === provider) ?? defaultVPSProvider);
  let loading = $state(false);
  let error = $state('');

  onMount(async () => {
    if (!isAuthInitialized()) {
      await new Promise((resolve) => setTimeout(resolve, 80));
    }
    if (!isLoggedIn()) {
      window.location.href = '/login';
    }
  });

  function handleProviderChange(event: Event) {
    const value = (event.currentTarget as HTMLSelectElement).value;
    const config = vpsProviderConfigs.find((item) => item.value === value);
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
      if (!vpsProviderConfigs.some((config) => config.value === provider)) {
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
      if (!doctor?.runtime_available || checkedSignature !== connectionSignature) {
        error = 'Check the prepared host before attaching it'; return;
      }
      if (!toolsImage.trim()) { error = 'Provide a pinned runtime tools image or run host init with --tools-image'; return; }
      if (accessMode === 'ssh' && !fingerprintConfirmed) { error = 'Verify and confirm the observed SSH fingerprint'; return; }
    }

    loading = true;
    try {
      const result = providerMode
        ? await createVPS({ name: trimmedName, access_mode: 'ssh', provider, region, provider_size: providerSize })
        : await attachVPS({ ...attachmentInput(), ssh_host_key_fingerprint: accessMode === 'ssh' ? doctor?.ssh_host_key_fingerprint : '' });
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
            Attach a prepared Rootless host, or provision a new server.
          {:else}
            Attach a prepared Rootless host.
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
            Bring your own server, or provision one through a cloud provider.
          {:else if $capabilities.multi_host}
            Attach an already prepared Rootless runtime.
          {:else}
            Attach an already prepared Rootless runtime.
          {/if}
        </Card.Description>
      </Card.Header>
      <Card.Content>
        <form class="space-y-5" onsubmit={handleSubmit} data-testid="vps-create-form">
          <div class="space-y-2">
            <Label for="vps-name">Name</Label>
            <Input id="vps-name" bind:value={name} placeholder="my-vps" required data-testid="vps-create-name" />
          </div>

          {#if $capabilities.provider_host_create}
            <div class="space-y-3">
              <Label>Create mode</Label>
              <div class="grid gap-3 md:grid-cols-2">
                <label class="flex cursor-pointer items-start gap-3 rounded-xl border bg-background px-3 py-3 text-sm">
                  <input type="radio" bind:group={createMode} value="existing" class="mt-0.5" data-testid="vps-create-mode-existing" />
                  <span>
                    <span class="block font-medium">I have a server</span>
                    <span class="text-muted-foreground block text-xs">
                      {#if $capabilities.local_host}Use its dedicated runtime account via SSH or locally.{:else}Use its dedicated runtime account via SSH.{/if}
                    </span>
                  </span>
                </label>
                <label class="flex cursor-pointer items-start gap-3 rounded-xl border bg-background px-3 py-3 text-sm">
                  <input type="radio" bind:group={createMode} value="provider" class="mt-0.5" data-testid="vps-create-mode-provider" />
                  <span>
                    <span class="block font-medium">Provision via cloud provider</span>
                    <span class="text-muted-foreground block text-xs">Prepares a dedicated Rootless runtime account at first boot.</span>
                  </span>
                </label>
              </div>
            </div>
          {/if}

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
                    {#each vpsProviderConfigs as config (config.value)}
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
              <div class="space-y-2">
                <Label for="vps-access-mode">Connect to runtime</Label>
                <select id="vps-access-mode" bind:value={accessMode} data-testid="vps-create-access-mode" class="border-input bg-background h-10 w-full rounded-md border px-3 text-sm">
                  <option value="ssh">SSH to dedicated runtime account</option>
                  {#if $capabilities.local_host}<option value="local">Use this machine as the current PocketCargo user</option>{/if}
                </select>
              </div>
              <p class="text-muted-foreground text-sm">An administrator first runs <code>pocketcargo host install --user pcops</code>. Then run <code>pocketcargo host init</code> as the ordinary runtime owner; first initialization needs verified Docker bundles. Attachment does not install system packages or change SSH settings.</p>
              {#if accessMode === 'ssh'}
                <div class="grid gap-4 md:grid-cols-3">
                  <div class="space-y-2 md:col-span-2"><Label for="vps-ip">SSH address</Label><Input id="vps-ip" bind:value={ip} placeholder="203.0.113.10" required data-testid="vps-create-ip" /></div>
                  <div class="space-y-2"><Label for="vps-ssh-port">SSH port</Label><Input id="vps-ssh-port" type="number" bind:value={sshPort} min="1" max="65535" data-testid="vps-create-ssh-port" /></div>
                </div>
                <div class="space-y-2"><Label for="vps-ssh-user">Runtime owner</Label><Input id="vps-ssh-user" bind:value={sshUser} placeholder="pcops" required data-testid="vps-create-ssh-user" /></div>
                <div class="space-y-2">
                  <Label for="vps-ssh-key">Runtime owner's SSH private key</Label>
                  <textarea id="vps-ssh-key" bind:value={sshKey} rows="6" required data-testid="vps-create-ssh-key" class="border-input bg-background w-full rounded-md border px-3 py-2 font-mono text-sm"></textarea>
                </div>
                <div class="space-y-2"><Label for="vps-fingerprint">Expected SSH host fingerprint (optional for the first check)</Label><Input id="vps-fingerprint" bind:value={expectedFingerprint} placeholder="SHA256:..." /></div>
              {/if}
              <div class="space-y-2"><Label for="vps-tools-image">Pinned runtime tools image</Label><Input id="vps-tools-image" bind:value={toolsImage} placeholder="Read from host init, or enter repository@sha256:..." data-testid="vps-tools-image" /></div>
              <Button type="button" variant="outline" onclick={checkHost} disabled={loading} data-testid="vps-check-host">{loading ? 'Checking...' : 'Check host'}</Button>
              {#if doctor}
                {#if checkedSignature !== connectionSignature}<p class="text-sm">Connection settings changed. Check the host again.</p>
                {:else if doctor.runtime_available}
                  <p class="text-sm">Rootless runtime is ready for agent setup: <strong>{doctor.profile?.owner_user}</strong> (UID {doctor.profile?.owner_uid}).</p>
                  {#if accessMode === 'ssh'}
                    <p class="break-all font-mono text-xs">{doctor.ssh_host_key_fingerprint}</p>
                    <label class="flex items-start gap-2 text-sm"><input type="checkbox" bind:checked={fingerprintConfirmed} class="mt-1" />I verified this fingerprint matches my server.</label>
                  {/if}
                {:else}
                  <ul class="list-inside list-disc text-sm">{#each doctor.checks.filter((check) => !check.ok) as check}<li>{check.detail}</li>{/each}</ul>
                {/if}
              {/if}
            </div>
          {/if}

          <Button type="submit" disabled={loading} data-testid="vps-create-submit">
            {#if loading}
              Creating...
            {:else}
              {createMode === 'provider' ? 'Create VPS' : 'Attach host'}
            {/if}
          </Button>
        </form>
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header><Card.Title>Host setup</Card.Title><Card.Description>One-time preparation, then ordinary-user operation.</Card.Description></Card.Header>
      <Card.Content class="space-y-4 text-sm text-muted-foreground">
        <div class="flex gap-3"><Server class="mt-0.5 size-4 shrink-0" /><p>Local attachment uses the account running PocketCargo. A runtime owned by another account can be reached through SSH, including on this machine.</p></div>
        <div class="flex gap-3"><Lock class="mt-0.5 size-4 shrink-0" /><p>The runtime account needs no sudo or membership in the system Docker group. Existing rootful hosts stay on their current runtime.</p></div>
        {#if $capabilities.provider_host_create}<div class="flex gap-3"><Cloud class="mt-0.5 size-4 shrink-0" /><p>DigitalOcean creation requires an installation bootstrap manifest with verified Linux assets and a pinned tools image.</p></div>{/if}
      </Card.Content>
    </Card.Root>
  </div>
</div>
