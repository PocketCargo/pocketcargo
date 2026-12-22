<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { page } from '$app/stores';
  import { retryHostAttachment, deleteVPS, fetchInstances, getVPS, getVPSCredentials, isAuthInitialized, isLoggedIn, syncVPSAgent, upgradeVPSAgent, type Instance, type VPSCredentials, type VPS } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import * as Table from '$lib/components/ui/table';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { ArrowUp, Boxes, Plus, RefreshCw, Trash2, Waypoints } from 'lucide-svelte';

  const vpsId = $page.params.id || '';
  let vps = $state<VPS | null>(null);
  let instances = $state<Instance[]>([]);
  let loading = $state(true);
  let error = $state('');
  let deleting = $state(false);
  let retrying = $state(false);
  let syncingAgent = $state(false);
  let syncAgentMessage = $state('');
  let syncAgentError = $state('');
  let upgradingAgent = $state(false);
  let upgradeAgentMessage = $state('');
  let upgradeAgentError = $state('');
  let upgradeAgentTaskId = $state('');
  let credentials = $state<VPSCredentials | null>(null);
  let credentialsLoading = $state(false);
  let credentialsError = $state('');
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  function statusBadgeClass(status: string) {
    switch (status) {
      case 'running':
        return 'border-emerald-200 bg-emerald-50 text-emerald-700';
      case 'provisioning':
      case 'creating':
      case 'deleting':
      case 'migrating':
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

  function combinedStatus(item: VPS) {
    if (item.group_status === item.host_status) return item.group_status;
    return `${item.group_status} / ${item.host_status}`;
  }

  function isRunning(item: VPS | null): boolean {
    if (!item) return false;
    return item.group_status === 'running' && item.host_status === 'running';
  }

  function isTransient(item: VPS | null): boolean {
    if (!item) return false;
    const states = [item.group_status, item.host_status];
    return states.some((state) => state === 'creating' || state === 'provisioning' || state === 'deleting');
  }

  async function loadData(silent = false) {
    if (!vpsId) {
      error = 'Missing VPS id';
      loading = false;
      return;
    }
    if (!silent) {
      loading = true;
      error = '';
    }
    try {
      const loadedVps = await getVPS(vpsId);
      vps = loadedVps;
      instances = await fetchInstances({ groupId: loadedVps.group_id, limit: 200 });
    } catch (err) {
      if (!silent) {
        error = err instanceof Error ? err.message : 'Failed to load VPS detail';
      }
    } finally {
      if (!silent) {
        loading = false;
      }
    }
  }

  async function refreshIfTransient() {
    if (!isTransient(vps)) return;
    await loadData(true);
  }

  async function handleRetry() {
    if (!vps) return;
    retrying = true;
    error = '';
    try {
      await retryHostAttachment(vps.vps_id);
      await loadData();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to retry attachment';
    } finally {
      retrying = false;
    }
  }

  async function handleSyncAgent() {
    if (!vps) return;
    syncingAgent = true;
    syncAgentMessage = '';
    syncAgentError = '';
    try {
      await syncVPSAgent(vps.vps_id);
      syncAgentMessage = 'Backup agent configuration synchronized.';
      await loadData(true);
    } catch (err) {
      syncAgentError = err instanceof Error ? err.message : 'Failed to sync backup agent';
    } finally {
      syncingAgent = false;
    }
  }

  async function handleUpgradeAgent() {
    if (!vps) return;
    if (!confirm('Upgrade the host backup agent to the configured PocketCargo release? The agent container will be briefly recreated.')) {
      return;
    }
    upgradingAgent = true;
    upgradeAgentMessage = '';
    upgradeAgentError = '';
    upgradeAgentTaskId = '';
    try {
      const response = await upgradeVPSAgent(vps.vps_id);
      upgradeAgentTaskId = response.task_id;
      upgradeAgentMessage = `Upgrade queued for ${response.release}.`;
      await loadData(true);
    } catch (err) {
      upgradeAgentError = err instanceof Error ? err.message : 'Failed to upgrade backup agent';
    } finally {
      upgradingAgent = false;
    }
  }

  async function revealCredentials() {
    credentialsLoading = true;
    credentialsError = '';
    try {
      credentials = await getVPSCredentials(vpsId);
    } catch (err) {
      credentialsError = err instanceof Error ? err.message : 'Failed to load credentials';
    } finally {
      credentialsLoading = false;
    }
  }

  function hideCredentials() {
    credentials = null;
    credentialsError = '';
  }

  async function handleDelete() {
    if (!vps) return;
    if (!confirm(`Delete VPS "${vps.name}"?`)) return;
    deleting = true;
    error = '';
    try {
      await deleteVPS(vps.vps_id);
      window.location.href = '/vps';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to delete VPS';
    } finally {
      deleting = false;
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
    pollTimer = setInterval(refreshIfTransient, 3000);
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
  });
</script>

<div class="mx-auto flex w-full max-w-7xl flex-col gap-6" data-testid="vps-detail-page">
  <a href="/vps" class="text-muted-foreground hover:text-foreground inline-flex w-fit items-center gap-2 text-sm transition-colors">
    <Waypoints class="size-4 rotate-180" />
    Back to VPS
  </a>

  {#if error}
    <Alert variant="destructive" data-testid="vps-detail-error">
      <AlertTitle>Failed to load VPS</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  {#if loading}
    <Card.Root>
      <Card.Content class="py-10 text-sm text-muted-foreground">Loading VPS detail...</Card.Content>
    </Card.Root>
  {:else if vps}
    <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
      <div class="space-y-3">
        <Badge variant="outline" class={statusBadgeClass(combinedStatus(vps))}>
          {combinedStatus(vps)}
        </Badge>
        <div>
          <h1 class="text-3xl font-semibold tracking-tight">{vps.name}</h1>
          <p class="text-muted-foreground mt-1 text-sm">
            <code>{vps.vps_id}</code>
          </p>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <Button variant="outline" onclick={loadData} disabled={loading}>
          <RefreshCw class={loading ? 'size-4 animate-spin' : 'size-4'} />
          Refresh
        </Button>
        {#if isRunning(vps)}
          <Button variant="outline" onclick={handleSyncAgent} disabled={syncingAgent || upgradingAgent || loading}>
            <RefreshCw class={syncingAgent ? 'size-4 animate-spin' : 'size-4'} />
            {syncingAgent ? 'Syncing agent...' : 'Sync agent'}
          </Button>
        {/if}
        {#if isRunning(vps) && vps.runtime_kind === 'rootless'}
          <Button variant="outline" onclick={handleUpgradeAgent} disabled={upgradingAgent || syncingAgent || loading} data-testid="vps-upgrade-agent">
            <ArrowUp class={upgradingAgent ? 'size-4 animate-bounce' : 'size-4'} />
            {upgradingAgent ? 'Queueing upgrade...' : 'Upgrade agent'}
          </Button>
        {/if}
        <Button href={`/instances/new?vps_id=${encodeURIComponent(vps.vps_id)}`} disabled={!isRunning(vps)}>
          <Plus class="size-4" />
          Create Instance
        </Button>
        {#if (vps.setup_mode === 'attach_rootless' || vps.setup_mode === 'provider_rootless' || vps.setup_mode === 'bootstrap_rootless') && vps.host_status === 'error'}
          <Button variant="outline" onclick={handleRetry} disabled={retrying}>
            {retrying ? 'Retrying...' : 'Retry setup'}
          </Button>
        {/if}
        <Button variant="destructive" onclick={handleDelete} disabled={deleting || vps.group_status === 'deleted'}>
          <Trash2 class="size-4" />
          Delete VPS
        </Button>
      </div>
    </section>

    {#if vps.error_message}
      <Alert variant="destructive" data-testid="vps-detail-runtime-error">
        <AlertTitle>VPS setup failed</AlertTitle>
        <AlertDescription class="break-words whitespace-pre-wrap">{vps.error_message}</AlertDescription>
      </Alert>
    {/if}

    {#if syncAgentError}
      <Alert variant="destructive" data-testid="vps-detail-sync-agent-error">
        <AlertTitle>Backup agent sync failed</AlertTitle>
        <AlertDescription class="break-words whitespace-pre-wrap">{syncAgentError}</AlertDescription>
      </Alert>
    {:else if syncAgentMessage}
      <Alert data-testid="vps-detail-sync-agent-success">
        <AlertTitle>Backup agent synchronized</AlertTitle>
        <AlertDescription>{syncAgentMessage}</AlertDescription>
      </Alert>
    {/if}

    {#if upgradeAgentError}
      <Alert variant="destructive" data-testid="vps-detail-upgrade-agent-error">
        <AlertTitle>Backup agent upgrade failed</AlertTitle>
        <AlertDescription class="break-words whitespace-pre-wrap">{upgradeAgentError}</AlertDescription>
      </Alert>
    {:else if upgradeAgentMessage}
      <Alert data-testid="vps-detail-upgrade-agent-success">
        <AlertTitle>Backup agent upgrade queued</AlertTitle>
        <AlertDescription>
          {upgradeAgentMessage}
          {#if upgradeAgentTaskId}
            <a class="font-medium text-sky-700 hover:underline" href={`/tasks/${upgradeAgentTaskId}`}>View task {upgradeAgentTaskId}</a>
          {/if}
        </AlertDescription>
      </Alert>
    {/if}

    <section class="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
      <Card.Root>
        <Card.Header>
          <Card.Description>Access mode</Card.Description>
          <Card.Title class="text-base">{vps.access_mode}</Card.Title>
          <Card.Description>{vps.runtime_kind || 'legacy_unknown'}{vps.runtime_owner ? ` / ${vps.runtime_owner}` : ''}</Card.Description>
          {#if vps.runtime_tools_image}
            <Card.Description class="break-all text-xs">Tools pin <code>{vps.runtime_tools_image}</code></Card.Description>
          {/if}
        </Card.Header>
      </Card.Root>
      <Card.Root>
        <Card.Header>
          <Card.Description>IP</Card.Description>
          <Card.Title class="text-base">{vps.ip || '-'}</Card.Title>
        </Card.Header>
      </Card.Root>
      <Card.Root>
        <Card.Header>
          <Card.Description>Instance count</Card.Description>
          <Card.Title class="text-base">{instances.length}</Card.Title>
        </Card.Header>
      </Card.Root>
    </section>

    {#if vps.access_mode === 'ssh' && vps.host_status === 'running'}
      <Card.Root>
        <Card.Header class="flex flex-row items-start justify-between gap-4">
          <div class="space-y-1">
            <Card.Title>Managed credentials</Card.Title>
            <Card.Description>Runtime-owner key and recovery password generated by PocketCargo. Reveal only when needed.</Card.Description>
          </div>
          {#if credentials}
            <Button variant="outline" onclick={hideCredentials}>Hide</Button>
          {:else}
            <Button variant="outline" onclick={revealCredentials} disabled={credentialsLoading}>
              {credentialsLoading ? 'Loading...' : 'Reveal'}
            </Button>
          {/if}
        </Card.Header>
        {#if credentialsError}
          <Card.Content><p class="text-sm text-red-600">{credentialsError}</p></Card.Content>
        {:else if credentials}
          <Card.Content class="space-y-4 text-sm">
            <p class="text-muted-foreground">Do not paste these values into logs or shared channels. Store the recovery password in a password manager.</p>
            <div><div class="font-medium">Runtime owner</div><code>{credentials.ssh_user}@{credentials.ip}:{credentials.ssh_port}</code></div>
            <div><div class="font-medium">Public key</div><pre class="bg-muted overflow-x-auto rounded-md p-3 text-xs whitespace-pre-wrap break-all">{credentials.ssh_public_key || '-'}</pre></div>
            <div><div class="font-medium">Private key</div><pre class="bg-muted overflow-x-auto rounded-md p-3 text-xs whitespace-pre-wrap break-all">{credentials.ssh_private_key || '-'}</pre></div>
            <div><div class="font-medium">Recovery password</div><code>{credentials.ssh_password_exists ? credentials.ssh_password : '-'}</code></div>
          </Card.Content>
        {/if}
      </Card.Root>
    {/if}

    <Card.Root>
      <Card.Header>
        <Card.Title>Instances on this VPS</Card.Title>
        <Card.Description>
          {#if isRunning(vps)}
            Runtime is healthy. You can create/start instances.
          {:else}
            VPS is not fully running. Instance create/start may be blocked.
          {/if}
        </Card.Description>
      </Card.Header>
      <Card.Content>
        {#if instances.length === 0}
          <p class="text-muted-foreground text-sm">No instances yet.</p>
        {:else}
          <Table.Root>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Status</Table.Head>
                <Table.Head>Port</Table.Head>
                <Table.Head>Domain</Table.Head>
                <Table.Head class="text-right">Action</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {#each instances as item}
                <Table.Row>
                  <Table.Cell>
                    <div class="flex flex-col gap-1">
                      <span class="font-medium">{item.name}</span>
                      <span class="text-muted-foreground text-xs">
                        <code>{item.id}</code>
                      </span>
                    </div>
                  </Table.Cell>
                  <Table.Cell>
                    <Badge variant="outline" class={statusBadgeClass(item.status)}>{item.status}</Badge>
                  </Table.Cell>
                  <Table.Cell>{item.host_port || '-'}</Table.Cell>
                  <Table.Cell>{item.domain || '-'}</Table.Cell>
                  <Table.Cell class="text-right">
                    <Button size="sm" variant="outline" href={`/instances/${item.id}`}>
                      View
                    </Button>
                  </Table.Cell>
                </Table.Row>
              {/each}
            </Table.Body>
          </Table.Root>
        {/if}
      </Card.Content>
    </Card.Root>
  {/if}
</div>
