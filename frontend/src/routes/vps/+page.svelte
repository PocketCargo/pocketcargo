<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { deleteVPS, fetchVPS, isAuthInitialized, isLoggedIn, type VPS } from '$lib/api';
  import { capabilities } from '$lib/stores/capabilities';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import * as Table from '$lib/components/ui/table';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Boxes, Plus, RefreshCw, Server, Trash2 } from 'lucide-svelte';

  let vpsList = $state<VPS[]>([]);
  let loading = $state(true);
  let error = $state('');
  let deletingId = $state('');
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  function statusBadgeClass(status: string) {
    switch (status) {
      case 'running':
        return 'border-emerald-200 bg-emerald-50 text-emerald-700';
      case 'provisioning':
      case 'creating':
      case 'deleting':
        return 'border-amber-200 bg-amber-50 text-amber-700';
      case 'error':
        return 'border-red-200 bg-red-50 text-red-700';
      case 'deleted':
      case 'stopped':
        return 'border-zinc-200 bg-zinc-100 text-zinc-700';
      default:
        return 'border-sky-200 bg-sky-50 text-sky-700';
    }
  }

  function summarizeStatus(item: VPS) {
    if (item.group_status === item.host_status) return item.group_status;
    return `${item.group_status} / ${item.host_status}`;
  }

  async function loadData() {
    loading = true;
    error = '';
    try {
      vpsList = await fetchVPS();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to load VPS';
    } finally {
      loading = false;
    }
  }

  function isTransientStatus(status: string) {
    return status === 'creating' || status === 'provisioning' || status === 'deleting';
  }

  function hasTransientStatus() {
    return vpsList.some((item) => isTransientStatus(item.group_status) || isTransientStatus(item.host_status));
  }

  async function refreshIfTransitional() {
    if (!hasTransientStatus()) return;
    try {
      vpsList = await fetchVPS();
    } catch {
      // Keep the last snapshot and retry on the next tick.
    }
  }

  async function handleDelete(item: VPS) {
    if (!confirm(`Delete VPS "${item.name}"? This will queue instance teardown first.`)) {
      return;
    }
    deletingId = item.vps_id;
    error = '';
    try {
      await deleteVPS(item.vps_id);
      await loadData();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to delete VPS';
    } finally {
      deletingId = '';
    }
  }

  onMount(async () => {
    if (!isAuthInitialized()) {
      await new Promise((resolve) => setTimeout(resolve, 80));
    }
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }
    await loadData();
    pollTimer = setInterval(refreshIfTransitional, 3000);
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
  });
</script>

<div class="mx-auto flex w-full max-w-7xl flex-col gap-6" data-testid="vps-page">
  <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
    <div class="space-y-3">
      <Badge variant="outline" class="border-sky-200 bg-sky-50 text-sky-700">Core VPS</Badge>
      <div>
        <h1 class="text-3xl font-semibold tracking-tight" data-testid="vps-heading">My VPS</h1>
        <p class="text-muted-foreground mt-1 max-w-2xl text-sm">
          {#if $capabilities.multi_host}
            Manage multiple hosts. Each VPS maps to one host + one group.
          {:else}
            One active VPS at a time. Each VPS maps to one host + one group.
          {/if}
        </p>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <Button variant="outline" onclick={loadData} disabled={loading}>
        <RefreshCw class={loading ? 'size-4 animate-spin' : 'size-4'} />
        Refresh
      </Button>
      <Button href="/instances">
        <Boxes class="size-4" />
        Instances
      </Button>
      <Button href="/vps/new" data-testid="vps-create-link">
        <Plus class="size-4" />
        Create VPS
      </Button>
    </div>
  </section>

  <section class="grid gap-4 md:grid-cols-3">
    <Card.Root>
      <Card.Header>
        <Card.Description>Total VPS</Card.Description>
        <Card.Title class="flex items-center justify-between gap-3">
          <span>{vpsList.length}</span>
          <Server class="text-muted-foreground size-4" />
        </Card.Title>
      </Card.Header>
      <Card.Content class="text-muted-foreground text-sm">
        Includes provisioning, running, and deleting states.
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Description>Running</Card.Description>
        <Card.Title class="flex items-center justify-between gap-3">
          <span>{vpsList.filter((item) => item.group_status === 'running' && item.host_status === 'running').length}</span>
          <Server class="text-muted-foreground size-4" />
        </Card.Title>
      </Card.Header>
      <Card.Content class="text-muted-foreground text-sm">
        Ready to host and run instances.
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Description>Need attention</Card.Description>
        <Card.Title class="flex items-center justify-between gap-3">
          <span>{vpsList.filter((item) => item.group_status === 'error' || item.host_status === 'error').length}</span>
          <Server class="text-muted-foreground size-4" />
        </Card.Title>
      </Card.Header>
      <Card.Content class="text-muted-foreground text-sm">
        Provisioning failure or runtime health issue.
      </Card.Content>
    </Card.Root>
  </section>

  {#if error}
    <Alert variant="destructive" data-testid="vps-error">
      <AlertTitle>Failed to load VPS</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  {#if loading}
    <Card.Root>
      <Card.Content class="py-10 text-sm text-muted-foreground" data-testid="vps-loading">
        Loading VPS...
      </Card.Content>
    </Card.Root>
  {:else if vpsList.length === 0}
    <Card.Root>
      <Card.Content class="flex flex-col items-start gap-4 py-10">
        <div class="space-y-1">
          <h2 class="text-lg font-semibold">No VPS yet</h2>
          <p class="text-muted-foreground text-sm" data-testid="vps-empty">
            {#if $capabilities.multi_host}
              Create your first VPS, then create instances on it. You can add more hosts later.
            {:else}
              Create one VPS first, then create instances on it.
            {/if}
          </p>
        </div>
        <Button href="/vps/new">
          <Plus class="size-4" />
          Create VPS
        </Button>
      </Card.Content>
    </Card.Root>
  {:else}
    <Card.Root>
      <Card.Header>
        <Card.Title>VPS inventory</Card.Title>
        <Card.Description>Host/group status, access mode, and managed instance count.</Card.Description>
      </Card.Header>
      <Card.Content>
        <Table.Root data-testid="vps-table">
          <Table.Header>
            <Table.Row>
              <Table.Head>Name</Table.Head>
              <Table.Head>Status</Table.Head>
              <Table.Head>Access</Table.Head>
              <Table.Head>IP</Table.Head>
              <Table.Head>Instances</Table.Head>
              <Table.Head>Updated</Table.Head>
              <Table.Head class="text-right">Actions</Table.Head>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {#each vpsList as item}
              <Table.Row data-testid={`vps-row-${item.vps_id}`}>
                <Table.Cell>
                  <div class="flex flex-col gap-1">
                    <a href={`/vps/${item.vps_id}`} class="font-medium hover:underline">
                      {item.name}
                    </a>
                    <span class="text-muted-foreground text-xs">
                      <code>{item.vps_id}</code>
                    </span>
                  </div>
                </Table.Cell>
                <Table.Cell>
                  <div class="flex flex-col gap-1">
                    <Badge variant="outline" class={`w-fit ${statusBadgeClass(summarizeStatus(item))}`}>
                      {summarizeStatus(item)}
                    </Badge>
                    {#if item.error_message}
                      <span class="text-xs break-words text-red-600" data-testid={`vps-error-${item.vps_id}`}>{item.error_message}</span>
                    {/if}
                  </div>
                </Table.Cell>
                <Table.Cell>{item.access_mode}</Table.Cell>
                <Table.Cell>{item.ip || '-'}</Table.Cell>
                <Table.Cell>{item.instance_count}</Table.Cell>
                <Table.Cell>{new Date(item.updated_at).toLocaleString()}</Table.Cell>
                <Table.Cell class="text-right">
                  <div class="flex justify-end gap-2">
                    <Button size="sm" variant="outline" href={`/vps/${item.vps_id}`}>
                      View
                    </Button>
                    <Button
                      size="sm"
                      variant="destructive"
                      disabled={deletingId === item.vps_id || item.group_status === 'deleted'}
                      onclick={() => handleDelete(item)}
                    >
                      <Trash2 class="size-4" />
                      Delete
                    </Button>
                  </div>
                </Table.Cell>
              </Table.Row>
            {/each}
          </Table.Body>
        </Table.Root>
      </Card.Content>
    </Card.Root>
  {/if}
</div>
