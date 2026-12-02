<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { page } from '$app/stores';
  import { getInstance, getInstanceLogs, isAuthInitialized, isLoggedIn, type Instance } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { RefreshCw, Terminal, Waypoints } from 'lucide-svelte';

  const instanceId = $page.params.id || '';
  let instance = $state<Instance | null>(null);
  let loading = $state(true);
  let error = $state('');
  let logsLoading = $state(false);
  let logsError = $state('');
  let logsNotice = $state('');
  let logsText = $state('');
  let tailInput = $state('200');
  let autoRefresh = $state(false);
  let intervalId: ReturnType<typeof window.setInterval> | null = null;

  function parsedTail(): number {
    const value = Number(tailInput);
    if (!Number.isFinite(value) || value <= 0) return 200;
    return Math.min(Math.floor(value), 5000);
  }

  function isNoContainerError(message: string): boolean {
    return message.toLowerCase().includes('no container found for instance');
  }

  async function refreshLogs() {
    if (!instanceId) return;
    logsLoading = true;
    logsError = '';
    logsNotice = '';
    try {
      const payload = await getInstanceLogs(instanceId, { tail: parsedTail() });
      logsText = payload.logs || '';
    } catch (err) {
      const message = err instanceof Error ? err.message : 'Failed to load logs';
      if (isNoContainerError(message)) {
        logsText = '';
        if (instance?.status === 'running') {
          logsNotice = 'Instance status is running, but container metadata is missing. Stop/start after deploy, or republish to reconcile runtime state.';
        } else {
          logsNotice = 'No active container found for this instance. Start or publish the instance, then retry logs.';
        }
      } else {
        logsError = message;
      }
    } finally {
      logsLoading = false;
    }
  }

  function clearPoller() {
    if (intervalId !== null) {
      clearInterval(intervalId);
      intervalId = null;
    }
  }

  function syncPolling() {
    clearPoller();
    if (!autoRefresh) return;
    intervalId = window.setInterval(() => {
      void refreshLogs();
    }, 3000);
  }

  onMount(async () => {
    if (!instanceId) {
      error = 'No instance ID provided';
      loading = false;
      return;
    }

    if (!isAuthInitialized()) {
      await new Promise((resolve) => setTimeout(resolve, 80));
    }
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }

    try {
      instance = await getInstance(instanceId);
      if (!instance) {
        error = 'Instance not found';
      } else {
        await refreshLogs();
      }
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to load logs';
    } finally {
      loading = false;
    }
  });

  onDestroy(() => {
    clearPoller();
  });
</script>

<div class="mx-auto flex w-full max-w-7xl flex-col gap-6" data-testid="instance-logs-page">
  <a href={`/instances/${instanceId}`} class="text-muted-foreground hover:text-foreground inline-flex w-fit items-center gap-2 text-sm transition-colors">
    <Waypoints class="size-4 rotate-180" />
    Back to Instance
  </a>

  {#if loading}
    <Card.Root>
      <Card.Content class="py-10 text-sm text-muted-foreground">Loading logs...</Card.Content>
    </Card.Root>
  {:else if error}
    <Alert variant="destructive">
      <AlertTitle>Failed to load logs</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {:else if instance}
    <section class="space-y-3">
      <div class="flex flex-wrap items-center gap-2">
        <Badge variant="outline">{instance.status}</Badge>
      </div>
      <div>
        <h1 class="text-3xl font-semibold tracking-tight">Logs: {instance.name}</h1>
        <p class="text-muted-foreground mt-1 text-sm">
          Runtime logs from container <code>{instance.container_id || '-'}</code>.
        </p>
      </div>
    </section>

    <Card.Root>
      <Card.Header>
        <Card.Title>Container logs</Card.Title>
        <Card.Description>Tail and auto refresh controls for runtime logs.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-4">
        <div class="flex flex-wrap items-end gap-3">
          <div class="w-28 space-y-2">
            <Label for="log-tail">Tail</Label>
            <Input id="log-tail" type="number" min="1" max="5000" bind:value={tailInput} data-testid="instance-logs-tail" />
          </div>
          <Button variant="outline" onclick={refreshLogs} disabled={logsLoading} data-testid="instance-logs-refresh">
            <RefreshCw class={logsLoading ? 'size-4 animate-spin' : 'size-4'} />
            Refresh
          </Button>
          <label class="text-muted-foreground inline-flex h-10 items-center gap-2 text-sm">
            <input
              type="checkbox"
              bind:checked={autoRefresh}
              onchange={() => {
                syncPolling();
              }}
            />
            Auto refresh
          </label>
        </div>

        {#if logsError}
          <Alert variant="destructive" data-testid="instance-logs-error">
            <AlertTitle>Log request failed</AlertTitle>
            <AlertDescription>{logsError}</AlertDescription>
          </Alert>
        {/if}
        {#if logsNotice}
          <Alert data-testid="instance-logs-notice">
            <AlertTitle>No container yet</AlertTitle>
            <AlertDescription>{logsNotice}</AlertDescription>
          </Alert>
        {/if}

        <div class="overflow-hidden rounded-2xl border border-slate-800 bg-slate-950">
          <div class="flex items-center gap-2 border-b border-slate-800 px-4 py-3 text-slate-300">
            <Terminal class="size-4" />
            <span class="text-sm font-medium">Container output</span>
          </div>
          <pre class="max-h-[70vh] overflow-auto px-4 py-4 font-mono text-[12px] leading-6 text-slate-100" data-testid="instance-logs-output">{logsText || '(no logs)'}</pre>
        </div>
      </Card.Content>
    </Card.Root>
  {/if}
</div>
