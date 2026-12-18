<script lang="ts">
  import { onMount } from 'svelte';
  import { page } from '$app/stores';
  import { createInstance, fetchImageCatalog, fetchVPS, isAuthInitialized, isLoggedIn, type BackupMode, type CreateInstanceWarning, type CustomImage, type VPS } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Database, Server, ShieldCheck, Waypoints } from 'lucide-svelte';

  let vpsList = $state<VPS[]>([]);
  let runningVps = $state<VPS[]>([]);
  let selectedGroupId = $state('');
  let instanceName = $state('');
  let domain = $state('');
  let backupMode = $state<BackupMode>('daily_full');
  let corsOrigins = $state('');
  let loading = $state(false);
  let error = $state('');
  let warnings = $state<CreateInstanceWarning[]>([]);
  let images = $state<CustomImage[]>([]);
  let defaultImage = $state('');
  let selectedApplication = $state('');
  let selectedImageId = $state('');
  let pageLoading = $state(true);
  let catalogLoaded = $state(false);
  const applications = $derived([...new Set(images.map((image) => image.name))].sort());
  const imageVersions = $derived(images.filter((image) => image.name === selectedApplication));
  const selectedImage = $derived(images.find((image) => image.id === selectedImageId));

  function selectApplication(event: Event) {
    selectedApplication = (event.currentTarget as HTMLSelectElement).value;
    selectedImageId = images.find((image) => image.name === selectedApplication)?.id || '';
  }

  function isVpsRunning(item: VPS): boolean {
    return item.group_status === 'running' && item.host_status === 'running';
  }

  onMount(async () => {
    if (!isAuthInitialized()) {
      await new Promise((resolve) => setTimeout(resolve, 80));
    }
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }

    try {
      const [vps, catalog] = await Promise.all([fetchVPS(200), fetchImageCatalog()]);
      vpsList = vps;
      images = catalog.items;
      defaultImage = catalog.default_image;
      catalogLoaded = true;
      runningVps = vpsList.filter(isVpsRunning);

      const queryVpsID = $page.url.searchParams.get('vps_id') || '';
      if (queryVpsID) {
        const found = runningVps.find((item) => item.vps_id === queryVpsID);
        if (found) {
          selectedGroupId = found.group_id;
        }
      }
      if (!selectedGroupId && runningVps.length > 0) {
        selectedGroupId = runningVps[0].group_id;
      }
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to load instance configuration';
    } finally {
      pageLoading = false;
    }
  });

  async function handleSubmit(event: Event) {
    event.preventDefault();
    error = '';
    warnings = [];

    const name = instanceName.trim().toLowerCase();
    if (!catalogLoaded || (selectedApplication && !selectedImage)) {
      error = 'Please load and select a valid image before creating an instance';
      return;
    }
    if (!selectedGroupId) {
      error = 'Please select a running VPS';
      return;
    }
    if (!name) {
      error = 'Instance name is required';
      return;
    }
    if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(name)) {
      error = "Invalid instance name. Use lowercase letters, digits, '-', length 1-63.";
      return;
    }

    loading = true;
    try {
      const result = await createInstance({
        group_id: selectedGroupId,
        name,
        image_id: selectedImageId,
        domain: domain.trim().toLowerCase(),
        backup_mode: backupMode,
        cors_origins: corsOrigins.trim()
      });
      warnings = result.warnings || [];
      window.location.href = `/instances/${result.id}`;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to create instance';
    } finally {
      loading = false;
    }
  }
</script>

<div class="mx-auto flex w-full max-w-6xl flex-col gap-6" data-testid="instance-create-page">
  <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
    <div class="space-y-3">
      <Badge variant="outline" class="border-sky-200 bg-sky-50 text-sky-700">Instance</Badge>
      <div>
        <h1 class="text-3xl font-semibold tracking-tight" data-testid="instance-create-heading">Create Instance</h1>
        <p class="text-muted-foreground mt-1 max-w-2xl text-sm">
          Pick a running VPS and set the initial runtime and backup configuration.
        </p>
      </div>
    </div>

    <Button variant="outline" href="/instances">
      <Waypoints class="size-4 rotate-180" />
      Back to Instances
    </Button>
  </section>

  {#if error}
    <Alert variant="destructive" data-testid="instance-create-error">
      <AlertTitle>Unable to create instance</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  {#if pageLoading}
    <p class="text-muted-foreground text-sm" role="status">Loading instance configuration...</p>
  {:else if !catalogLoaded}
    <Button variant="outline" onclick={() => window.location.reload()}>Retry</Button>
  {:else if runningVps.length === 0}
    <Alert variant="destructive" data-testid="instance-create-no-vps">
      <AlertTitle>No running VPS available</AlertTitle>
      <AlertDescription>Create and bootstrap a VPS first.</AlertDescription>
    </Alert>
    <Button href="/vps/new">Go create VPS</Button>
  {:else}
    {#if warnings.length > 0}
      <Alert data-testid="instance-create-warnings">
        <AlertTitle>Precheck warnings</AlertTitle>
        <AlertDescription>
          {#each warnings as item}
            <div>{item.code}: {item.message}</div>
          {/each}
        </AlertDescription>
      </Alert>
    {/if}

    <div class="grid gap-6 xl:grid-cols-[minmax(0,1.65fr)_minmax(320px,1fr)]">
      <Card.Root>
        <Card.Header>
          <Card.Title>Runtime configuration</Card.Title>
          <Card.Description>Select an application image and configure its host, domain, and backups.</Card.Description>
        </Card.Header>
        <Card.Content>
          <form class="space-y-5" onsubmit={handleSubmit} data-testid="instance-create-form">
            <div class="space-y-2">
              <Label for="instance-name">Instance name</Label>
              <Input id="instance-name" bind:value={instanceName} placeholder="my-app" maxlength="63" required data-testid="instance-create-name" />
            </div>

            <div class="space-y-2">
              <Label for="instance-vps">Target VPS</Label>
              <select
                id="instance-vps"
                bind:value={selectedGroupId}
                data-testid="instance-create-vps"
                class="border-input bg-background ring-offset-background flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
              >
                {#each runningVps as item}
                  <option value={item.group_id}>{item.name} ({item.access_mode})</option>
                {/each}
              </select>
            </div>

            <div class="space-y-2">
              <Label for="instance-image-application">Application image</Label>
              <select id="instance-image-application" value={selectedApplication} onchange={selectApplication} data-testid="instance-create-image-application" class="border-input bg-background flex h-10 w-full rounded-md border px-3 py-2 text-sm">
                <option value="">PocketBase (default)</option>
                {#each applications as application}<option value={application}>{application}</option>{/each}
              </select>
              <p class="text-muted-foreground text-xs">Manage applications and versions in <a href="/settings" class="underline">Settings → Custom images</a>.</p>
            </div>

            <div class="space-y-2">
              <Label for="instance-image-version">Image version</Label>
              <select id="instance-image-version" bind:value={selectedImageId} disabled={!selectedApplication} data-testid="instance-create-image-version" class="border-input bg-background flex h-10 w-full rounded-md border px-3 py-2 text-sm disabled:opacity-60">
                {#if !selectedApplication}
                  <option value="">Installation default</option>
                {:else}
                  {#each imageVersions as image}<option value={image.id}>{image.version}</option>{/each}
                {/if}
              </select>
              <p class="text-muted-foreground break-all font-mono text-xs" data-testid="instance-create-image-reference">{selectedImage?.image || defaultImage}</p>
            </div>

            <div class="space-y-2">
              <Label for="instance-domain">Domain (optional)</Label>
              <Input id="instance-domain" bind:value={domain} placeholder="app.example.com" data-testid="instance-create-domain" />
              <p class="text-muted-foreground text-xs">Leave blank to receive an automatic subdomain when Cloudflare DNS is configured, or enter a custom domain. Without a writable Cloudflare token, configure DNS and TLS for the custom domain after creation.</p>
            </div>

            <div class="space-y-2">
              <Label for="instance-backup-mode">Backup mode</Label>
              <select
                id="instance-backup-mode"
                bind:value={backupMode}
                data-testid="instance-create-backup-mode"
                class="border-input bg-background ring-offset-background flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
              >
                <option value="daily_full">daily_full</option>
                <option value="streaming">streaming</option>
              </select>
            </div>

            <div class="space-y-2">
              <Label for="instance-cors">CORS origins (optional)</Label>
              <textarea
                id="instance-cors"
                bind:value={corsOrigins}
                rows="3"
                data-testid="instance-create-cors"
                placeholder="https://app.example.com, https://admin.example.com"
                class="border-input bg-background ring-offset-background flex w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
              ></textarea>
            </div>

            <Button type="submit" disabled={loading} data-testid="instance-create-submit">
              {loading ? 'Creating...' : 'Create Instance'}
            </Button>
          </form>
        </Card.Content>
      </Card.Root>

      <Card.Root>
        <Card.Header>
          <Card.Title>Notes</Card.Title>
          <Card.Description>Core create rules and constraints.</Card.Description>
        </Card.Header>
        <Card.Content class="space-y-4 text-sm text-muted-foreground">
          <div class="flex gap-3">
            <Server class="mt-0.5 size-4 shrink-0 text-foreground" />
            <p>Selected VPS must be in running status, otherwise create API returns conflict.</p>
          </div>
          <div class="flex gap-3">
            <Database class="mt-0.5 size-4 shrink-0 text-foreground" />
            <p>Host port is auto-allocated within 8080-8999 when omitted.</p>
          </div>
          <div class="flex gap-3">
            <ShieldCheck class="mt-0.5 size-4 shrink-0 text-foreground" />
            <p>Backup mode can be changed later only when instance is stopped.</p>
          </div>
        </Card.Content>
      </Card.Root>
    </div>
  {/if}
</div>
