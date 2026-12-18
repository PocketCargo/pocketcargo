<script lang="ts">
  import { onMount } from 'svelte';
  import { fetchInstances, fetchVPS, isAuthInitialized, isLoggedIn, type Instance, type VPS } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import * as Table from '$lib/components/ui/table';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Database, Plus, RefreshCw, Server } from 'lucide-svelte';

  let instances = $state<Instance[]>([]);
  let vpsMap = $state<Record<string, VPS>>({});
  let loading = $state(true);
  let error = $state('');

  function statusBadgeClass(status: string) {
    switch (status) {
      case 'running':
        return 'border-emerald-200 bg-emerald-50 text-emerald-700';
      case 'stopped':
        return 'border-zinc-200 bg-zinc-100 text-zinc-700';
      case 'migrating':
      case 'creating':
        return 'border-amber-200 bg-amber-50 text-amber-700';
      case 'error':
        return 'border-red-200 bg-red-50 text-red-700';
      default:
        return 'border-sky-200 bg-sky-50 text-sky-700';
    }
  }

  function vpsName(instance: Instance): string {
    const item = vpsMap[instance.group_id];
    return item ? item.name : instance.group_id;
  }

  async function loadData() {
    loading = true;
    error = '';
    try {
      const [loadedInstances, loadedVps] = await Promise.all([
        fetchInstances({ limit: 300 }),
        fetchVPS(200)
      ]);
      instances = loadedInstances;

      const nextMap: Record<string, VPS> = {};
      for (const item of loadedVps) {
        nextMap[item.group_id] = item;
      }
      vpsMap = nextMap;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to load instances';
    } finally {
      loading = false;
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
  });
</script>

<div class="mx-auto flex w-full max-w-7xl flex-col gap-6" data-testid="instances-page">
  <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
    <div class="space-y-3">
      <Badge variant="outline" class="border-sky-200 bg-sky-50 text-sky-700">PocketBase</Badge>
      <div>
        <h1 class="text-3xl font-semibold tracking-tight" data-testid="instances-heading">Instances</h1>
        <p class="text-muted-foreground mt-1 max-w-2xl text-sm">
          Manage lifecycle, content versions, env variables, logs, and backups.
        </p>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <Button variant="outline" onclick={loadData} disabled={loading}>
        <RefreshCw class={loading ? 'size-4 animate-spin' : 'size-4'} />
        Refresh
      </Button>
      <Button variant="outline" href="/vps">
        <Server class="size-4" />
        VPS
      </Button>
      <Button href="/instances/new" data-testid="instances-create-link">
        <Plus class="size-4" />
        Create Instance
      </Button>
    </div>
  </section>

  <section class="grid gap-4 md:grid-cols-3">
    <Card.Root>
      <Card.Header>
        <Card.Description>Total instances</Card.Description>
        <Card.Title class="flex items-center justify-between gap-3">
          <span>{instances.length}</span>
          <Database class="text-muted-foreground size-4" />
        </Card.Title>
      </Card.Header>
      <Card.Content class="text-muted-foreground text-sm">
        Includes running, stopped, migrating and retained instances.
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Description>Running</Card.Description>
        <Card.Title class="flex items-center justify-between gap-3">
          <span>{instances.filter((item) => item.status === 'running').length}</span>
          <Server class="text-muted-foreground size-4" />
        </Card.Title>
      </Card.Header>
      <Card.Content class="text-muted-foreground text-sm">
        Serving live traffic now.
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Description>Need attention</Card.Description>
        <Card.Title class="flex items-center justify-between gap-3">
          <span>{instances.filter((item) => item.status === 'error' || item.status === 'migrating').length}</span>
          <Server class="text-muted-foreground size-4" />
        </Card.Title>
      </Card.Header>
      <Card.Content class="text-muted-foreground text-sm">
        Runtime or queued transition states.
      </Card.Content>
    </Card.Root>
  </section>

  {#if error}
    <Alert variant="destructive" data-testid="instances-error">
      <AlertTitle>Failed to load instances</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  {#if loading}
    <Card.Root>
      <Card.Content class="py-10 text-sm text-muted-foreground" data-testid="instances-loading">
        Loading instances...
      </Card.Content>
    </Card.Root>
  {:else if instances.length === 0}
    <Card.Root>
      <Card.Content class="py-10">
        <div class="space-y-1">
          <h2 class="text-lg font-semibold">No instances yet</h2>
          <p class="text-muted-foreground text-sm" data-testid="instances-empty">
            Create one from a running VPS.
          </p>
        </div>
      </Card.Content>
    </Card.Root>
  {:else}
    <Card.Root>
      <Card.Header>
        <Card.Title>Instance inventory</Card.Title>
        <Card.Description>Linked VPS, runtime status, routing and backup mode.</Card.Description>
      </Card.Header>
      <Card.Content>
        <Table.Root data-testid="instances-table">
          <Table.Header>
            <Table.Row>
              <Table.Head>Name</Table.Head>
              <Table.Head>Status</Table.Head>
              <Table.Head>VPS</Table.Head>
              <Table.Head>Backup mode</Table.Head>
              <Table.Head>Domain</Table.Head>
              <Table.Head>Port</Table.Head>
              <Table.Head class="text-right">Action</Table.Head>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {#each instances as item}
              <Table.Row data-testid={`instance-row-${item.id}`}>
                <Table.Cell>
                  <div class="flex flex-col gap-1">
                    <span class="font-medium">{item.name}</span>
                    <span class="text-muted-foreground text-xs"><code>{item.id}</code></span>
                  </div>
                </Table.Cell>
                <Table.Cell>
                  <Badge variant="outline" class={statusBadgeClass(item.status)}>
                    {item.status}
                  </Badge>
                </Table.Cell>
                <Table.Cell>{vpsName(item)}</Table.Cell>
                <Table.Cell>{item.backup_mode}</Table.Cell>
                <Table.Cell>{item.domain || item.default_domain || '-'}</Table.Cell>
                <Table.Cell>{item.host_port || '-'}</Table.Cell>
                <Table.Cell class="text-right">
                  <Button size="sm" variant="outline" href={`/instances/${item.id}`}>
                    View
                  </Button>
                </Table.Cell>
              </Table.Row>
            {/each}
          </Table.Body>
        </Table.Root>
      </Card.Content>
    </Card.Root>
  {/if}
</div>
