<script lang="ts">
  import { onMount } from 'svelte';
  import { deleteCustomImage, fetchImageCatalog, isLoggedIn, saveCustomImage, type CustomImage } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Box, Pencil, Plus, Trash2 } from 'lucide-svelte';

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
  const applications = $derived([...new Set(images.map((item) => item.name))].sort());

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
      loaded = true;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load image settings';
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
