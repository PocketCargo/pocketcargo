<script lang="ts">
  import { onMount } from 'svelte';
  import {
    deleteCustomImage,
    discoverImageVersions,
    fetchImageCatalog,
    isLoggedIn,
    saveCustomImage,
    type CustomImage,
    type DiscoveredImageVersion,
    type ImageDiscovery
  } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Box, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-svelte';

  let images = $state<CustomImage[]>([]);
  let defaultImage = $state('');
  let loaded = $state(false);
  let busy = $state(false);
  let editingId = $state('');
  let name = $state('');
  let version = $state('');
  let reference = $state('');
  let deletingId = $state('');
  let error = $state('');
  let message = $state('');
  let defaultRepository = $state('');
  let discoverApp = $state('PocketBase');
  let discoverRepository = $state('');
  let discovery = $state<ImageDiscovery | null>(null);
  let discovering = $state(false);
  let discoverError = $state('');
  let discoverMessage = $state('');
  let addingVersion = $state('');
  let addingAll = $state(false);
  const applications = $derived([...new Set(images.map((item) => item.name))].sort());
  const missingVersions = $derived((discovery?.versions ?? []).filter((version) => versionStatus(version) === 'new'));

  onMount(() => {
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }
    load();
  });

  async function load() {
    error = '';
    try {
      const catalog = await fetchImageCatalog();
      images = catalog.items;
      defaultImage = catalog.default_image;
      defaultRepository = catalog.default_repository || repositoryFromImage(catalog.default_image);
      if (!discoverRepository.trim()) {
        discoverRepository = defaultRepository;
      }
      loaded = true;
      if (discoverRepository.trim()) {
        void refreshDiscovery();
      }
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load image settings';
    }
  }

  function repositoryFromImage(image: string) {
    let value = image.trim();
    const at = value.indexOf('@');
    if (at >= 0) value = value.slice(0, at);
    const slash = value.lastIndexOf('/');
    const colon = value.lastIndexOf(':');
    if (colon > slash) value = value.slice(0, colon);
    return value;
  }

  function versionStatus(version: DiscoveredImageVersion): 'default' | 'catalog' | 'new' {
    if (defaultImage && version.image === defaultImage) return 'default';
    const appName = discoverApp.trim().toLowerCase();
    if (
      images.some(
        (item) =>
          item.image === version.image ||
          (item.name.trim().toLowerCase() === appName && (item.version === version.version || item.version === version.tag))
      )
    ) {
      return 'catalog';
    }
    return 'new';
  }

  async function refreshDiscovery() {
    const repository = discoverRepository.trim();
    if (!repository) {
      discoverError = 'Enter an image repository to discover versions';
      return;
    }
    discovering = true;
    discoverError = '';
    discoverMessage = '';
    try {
      discovery = await discoverImageVersions(repository);
    } catch (err) {
      discovery = null;
      discoverError = err instanceof Error ? err.message : 'Unable to fetch registry versions';
    } finally {
      discovering = false;
    }
  }

  async function addDiscoveredVersion(version: DiscoveredImageVersion) {
    const appName = discoverApp.trim();
    if (!appName) {
      discoverError = 'Application name is required';
      return;
    }
    addingVersion = version.tag;
    discoverError = '';
    discoverMessage = '';
    try {
      const saved = await saveCustomImage({ name: appName, version: version.version, image: version.image });
      images = [...images.filter((item) => item.id !== saved.id), saved];
      discoverMessage = `Added ${appName} ${version.version} to the catalog. Existing instances keep their current image until explicitly changed.`;
    } catch (err) {
      discoverError = err instanceof Error ? err.message : 'Unable to add discovered version';
    } finally {
      addingVersion = '';
    }
  }

  async function addAllMissingVersions() {
    const appName = discoverApp.trim();
    if (!appName) {
      discoverError = 'Application name is required';
      return;
    }
    const pending = missingVersions;
    if (pending.length === 0) return;
    addingAll = true;
    discoverError = '';
    discoverMessage = '';
    let added = 0;
    const failed: string[] = [];
    try {
      for (const version of pending) {
        try {
          const saved = await saveCustomImage({ name: appName, version: version.version, image: version.image });
          images = [...images.filter((item) => item.id !== saved.id), saved];
          added++;
        } catch {
          failed.push(version.version);
        }
      }
      if (added > 0) {
        discoverMessage = `Added ${added} version${added === 1 ? '' : 's'} to the catalog. Existing instances keep their current image until explicitly changed.`;
      }
      if (failed.length > 0) {
        discoverError = `Unable to add: ${failed.join(', ')}`;
      }
    } finally {
      addingAll = false;
    }
  }

  function resetForm() {
    editingId = '';
    name = '';
    version = '';
    reference = '';
  }

  function edit(image: CustomImage) {
    editingId = image.id;
    name = image.name;
    version = image.version;
    reference = image.image;
    deletingId = '';
    error = '';
    message = '';
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    error = '';
    message = '';
    try {
      const saved = await saveCustomImage({ name: name.trim(), version: version.trim(), image: reference.trim() }, editingId);
      images = [...images.filter((item) => item.id !== saved.id), saved];
      resetForm();
      message = 'Image saved. It is now available for new instances and release drafts.';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to save image';
    } finally {
      busy = false;
    }
  }

  async function remove(id: string) {
    busy = true;
    error = '';
    message = '';
    try {
      await deleteCustomImage(id);
      images = images.filter((item) => item.id !== id);
      if (editingId === id) resetForm();
      deletingId = '';
      message = 'Image removed from the catalog. Existing instances keep their saved image.';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to delete image';
    } finally {
      busy = false;
    }
  }
</script>

<div class="mx-auto flex w-full max-w-6xl flex-col gap-6" data-testid="settings-page">
  <div>
    <h1 class="text-3xl font-semibold tracking-tight">Settings</h1>
    <p class="text-muted-foreground mt-2 text-sm">Manage the PocketBase applications available for deployment.</p>
  </div>

  {#if error}
    <Alert variant="destructive" data-testid="image-settings-error">
      <AlertTitle>Unable to update image settings</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
    {#if !loaded}<Button variant="outline" onclick={load}>Retry</Button>{/if}
  {/if}
  {#if message}
    <div role="status" class="rounded-xl border border-emerald-200 bg-emerald-50 p-4 text-sm text-emerald-900" data-testid="image-settings-success">{message}</div>
  {/if}

  {#if !loaded && !error}
    <p class="text-muted-foreground text-sm" role="status">Loading image settings...</p>
  {:else if loaded}
    <Card.Root data-testid="image-discovery-card">
      <Card.Header>
        <Card.Title>Discover versions</Card.Title>
        <Card.Description>Fetch available version tags from a public container registry. Adding versions only affects new instance selections and explicit release drafts; existing instances stay locked to their saved image and release.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-4">
        <div class="grid gap-4 md:grid-cols-2">
          <div class="space-y-2">
            <Label for="discover-application">Application name</Label>
            <Input id="discover-application" bind:value={discoverApp} maxlength="100" placeholder="PocketBase" data-testid="image-discovery-app" disabled={discovering || addingAll} />
            <p class="text-muted-foreground text-xs">New catalog entries will be grouped under this application name.</p>
          </div>
          <div class="space-y-2">
            <Label for="discover-repository">Image repository</Label>
            <Input id="discover-repository" bind:value={discoverRepository} maxlength="512" placeholder="ghcr.io/org/app" data-testid="image-discovery-repository" disabled={discovering || addingAll} />
            <p class="text-muted-foreground text-xs">Registry host and repository, without a tag. Public repositories only.</p>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-3">
          <Button type="button" variant="outline" onclick={refreshDiscovery} disabled={discovering || addingAll || !discoverRepository.trim()} data-testid="image-discovery-refresh">
            <RefreshCw class={discovering ? 'size-4 animate-spin' : 'size-4'} />{discovering ? 'Refreshing...' : 'Refresh versions'}
          </Button>
          {#if discovery}
            <span class="text-muted-foreground text-xs" data-testid="image-discovery-summary">
              {discovery.repository} · {discovery.versions.length} version{discovery.versions.length === 1 ? '' : 's'}
            </span>
          {/if}
        </div>
        {#if discoverError}
          <Alert variant="destructive" data-testid="image-discovery-error">
            <AlertTitle>Unable to discover versions</AlertTitle>
            <AlertDescription>{discoverError}</AlertDescription>
          </Alert>
        {/if}
        {#if discoverMessage}
          <div role="status" class="rounded-xl border border-emerald-200 bg-emerald-50 p-3 text-sm text-emerald-900" data-testid="image-discovery-success">{discoverMessage}</div>
        {/if}
        {#if discovery}
          {#if discovery.versions.length === 0}
            <p class="text-muted-foreground text-sm" data-testid="image-discovery-empty">No semantic version tags were found for this repository. Add a version manually below.</p>
          {:else}
            <div class="space-y-2" data-testid="image-discovery-results">
              {#each discovery.versions as version (version.tag)}
                {@const status = versionStatus(version)}
                <div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border p-3" data-testid="image-discovery-row">
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-2">
                      <p class="text-sm font-medium">{version.version}</p>
                      {#if version.prerelease}<span class="rounded-full bg-amber-100 px-2 py-0.5 text-[10px] font-medium text-amber-800">pre-release</span>{/if}
                      {#if status === 'catalog'}
                        <span class="rounded-full bg-emerald-100 px-2 py-0.5 text-[10px] font-medium text-emerald-800">In catalog</span>
                      {:else if status === 'default'}
                        <span class="rounded-full bg-sky-100 px-2 py-0.5 text-[10px] font-medium text-sky-800">Current default</span>
                      {/if}
                    </div>
                    <p class="text-muted-foreground mt-1 break-all font-mono text-xs">{version.image}</p>
                  </div>
                  {#if status === 'new'}
                    <Button type="button" size="sm" variant="outline" disabled={addingVersion !== '' || addingAll} onclick={() => addDiscoveredVersion(version)} data-testid={`image-discovery-add-${version.tag}`}>
                      {addingVersion === version.tag ? 'Adding...' : 'Add'}
                    </Button>
                  {/if}
                </div>
              {/each}
            </div>
            {#if missingVersions.length > 0}
              <div class="flex items-center justify-end">
                <Button type="button" size="sm" disabled={addingVersion !== '' || addingAll} onclick={addAllMissingVersions} data-testid="image-discovery-add-all">
                  <Plus class="size-4" />{addingAll ? 'Adding...' : `Add ${missingVersions.length} missing version${missingVersions.length === 1 ? '' : 's'}`}
                </Button>
              </div>
            {/if}
          {/if}
        {/if}
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Title>Custom images</Card.Title>
        <Card.Description>Add a version for each PocketBase application you want to deploy. Changes apply to future selections; existing instances and releases keep their saved configuration.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-5">
        <div class="rounded-xl border bg-muted/40 p-4">
          <div class="flex items-center gap-2 text-sm font-medium"><Box class="size-4" />PocketBase (default)</div>
          <p class="text-muted-foreground mt-2 break-all font-mono text-xs" data-testid="image-settings-default">{defaultImage}</p>
          <p class="text-muted-foreground mt-2 text-xs">Available without adding a custom image.</p>
        </div>
        {#each applications as application (application)}
          <section class="space-y-3" aria-label={application}>
            <h3 class="text-sm font-semibold">{application}</h3>
            {#each images.filter((item) => item.name === application).sort((a, b) => a.version.localeCompare(b.version)) as image (image.id)}
              <div class="rounded-xl border p-4" data-testid="custom-image-row">
                <div class="flex flex-wrap items-start justify-between gap-3">
                  <div class="min-w-0 flex-1">
                    <p class="text-sm font-medium">{image.version}</p>
                    <p class="text-muted-foreground mt-1 break-all font-mono text-xs">{image.image}</p>
                  </div>
                  <div class="flex gap-2">
                    <Button variant="outline" size="sm" disabled={busy} onclick={() => edit(image)} aria-label={`Edit ${image.name} ${image.version}`}><Pencil class="size-4" />Edit</Button>
                    <Button variant="outline" size="sm" disabled={busy} onclick={() => { deletingId = image.id; }} aria-label={`Delete ${image.name} ${image.version}`}><Trash2 class="size-4" />Delete</Button>
                  </div>
                </div>
                {#if deletingId === image.id}
                  <div class="mt-4 space-y-3 border-t pt-3">
                    <p class="text-sm">Remove this version from deployment choices? Existing instances will keep their saved image.</p>
                    <div class="flex gap-2">
                      <Button variant="destructive" size="sm" disabled={busy} onclick={() => remove(image.id)}>Remove version</Button>
                      <Button variant="outline" size="sm" disabled={busy} onclick={() => { deletingId = ''; }}>Cancel</Button>
                    </div>
                  </div>
                {/if}
              </div>
            {/each}
          </section>
        {:else}
          <p class="text-muted-foreground text-sm">No custom images yet. Add your first application version below.</p>
        {/each}
      </Card.Content>
    </Card.Root>

    <div class="grid gap-6 xl:grid-cols-[minmax(0,1.5fr)_minmax(300px,1fr)]">
      <Card.Root>
        <Card.Header>
          <Card.Title>{editingId ? 'Edit image version' : 'Add image version'}</Card.Title>
          <Card.Description>Use the same application name to group multiple versions.</Card.Description>
        </Card.Header>
        <Card.Content>
          <form onsubmit={save} class="space-y-4" data-testid="image-settings-form">
            <div class="space-y-2">
              <Label for="image-name">Application name</Label>
              <Input id="image-name" list="image-applications" bind:value={name} maxlength="100" required placeholder="My PocketBase App" data-testid="image-settings-name" disabled={busy} />
              <datalist id="image-applications">{#each applications as application}<option value={application}></option>{/each}</datalist>
            </div>
            <div class="space-y-2">
              <Label for="image-version">Application version</Label>
              <Input id="image-version" bind:value={version} maxlength="100" required placeholder="1.0.0" data-testid="image-settings-version" disabled={busy} />
              <p class="text-muted-foreground text-xs">Your application's release version, which may differ from its PocketBase framework version.</p>
            </div>
            <div class="space-y-2">
              <Label for="image-reference">Image reference</Label>
              <Input id="image-reference" bind:value={reference} maxlength="512" required placeholder="ghcr.io/your-org/my-app:1.0.0" data-testid="image-settings-reference" disabled={busy} />
              <p class="text-muted-foreground text-xs">Include a tag or sha256 digest. Use a digest to keep the exact image reproducible. Do not include registry credentials.</p>
            </div>
            <div class="flex gap-2">
              <Button type="submit" disabled={busy} data-testid="image-settings-save"><Plus class="size-4" />{busy ? 'Saving...' : editingId ? 'Save changes' : 'Add version'}</Button>
              {#if editingId}<Button type="button" variant="outline" disabled={busy} onclick={resetForm}>Cancel edit</Button>{/if}
            </div>
          </form>
        </Card.Content>
      </Card.Root>
      <Card.Root>
        <Card.Header><Card.Title>Image requirements</Card.Title></Card.Header>
        <Card.Content class="space-y-3 text-sm text-muted-foreground">
          <p>Images must run a PocketBase application compatible with the PocketCargo runtime:</p>
          <ul class="list-disc space-y-2 pl-5">
            <li>Listen on <code>0.0.0.0:8090</code>.</li>
            <li>Store the database in <code>/pb_data</code> and local attachments in <code>/pb_data/storage</code>.</li>
            <li>Use external hooks from <code>/pb_hooks</code> and migrations from <code>/pb_migrations</code> when supported by your application.</li>
            <li>Accept <code>--migrationsDir=/pb_migrations</code> as an extra entrypoint argument.</li>
            <li>Allow the application user to write to mounted data directories.</li>
          </ul>
          <p>PocketCargo mounts these directories over the image's files. Include Go code in your binary and manage external hooks and migrations through instance content versions.</p>
          <p>Use publicly pullable images. Registry login and credentials are not managed here. Saving an entry does not pull or verify the image.</p>
        </Card.Content>
      </Card.Root>
    </div>
  {/if}
</div>
