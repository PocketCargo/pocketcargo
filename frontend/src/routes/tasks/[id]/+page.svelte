<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { page } from '$app/stores';
  import { getTask, isAuthInitialized, isLoggedIn, type Task } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { ArrowLeft, RefreshCw } from 'lucide-svelte';

  const taskId = $page.params.id || '';
  let task = $state<Task | null>(null);
  let loading = $state(true);
  let error = $state('');
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  function statusBadgeClass(status: string) {
    switch (status) {
      case 'succeeded':
        return 'border-emerald-200 bg-emerald-50 text-emerald-700';
      case 'running':
        return 'border-sky-200 bg-sky-50 text-sky-700';
      case 'pending':
        return 'border-amber-200 bg-amber-50 text-amber-700';
      case 'failed':
        return 'border-red-200 bg-red-50 text-red-700';
      default:
        return 'border-zinc-200 bg-zinc-100 text-zinc-700';
    }
  }

  function formatTime(value: string | null): string {
    if (!value) return '-';
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
  }

  async function loadData(silent = false) {
    if (!taskId) {
      error = 'Missing task id';
      loading = false;
      return;
    }
    if (!silent) {
      loading = true;
      error = '';
    }
    try {
      task = await getTask(taskId);
    } catch (err) {
      if (!silent) {
        error = err instanceof Error ? err.message : 'Failed to load task';
      }
    } finally {
      if (!silent) {
        loading = false;
      }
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
    pollTimer = setInterval(() => {
      if (task && (task.status === 'pending' || task.status === 'running')) {
        loadData(true);
      }
    }, 3000);
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
  });
</script>

<div class="mx-auto flex w-full max-w-5xl flex-col gap-6" data-testid="task-detail-page">
  <a href="/tasks" class="text-muted-foreground hover:text-foreground inline-flex w-fit items-center gap-2 text-sm transition-colors">
    <ArrowLeft class="size-4" />
    Back to tasks
  </a>

  {#if error}
    <Alert variant="destructive" data-testid="task-detail-error">
      <AlertTitle>Failed to load task</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  {#if loading}
    <Card.Root>
      <Card.Content class="text-muted-foreground py-10 text-sm">Loading task...</Card.Content>
    </Card.Root>
  {:else if task}
    <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
      <div class="space-y-3">
        <Badge variant="outline" class={statusBadgeClass(task.status)}>{task.status}</Badge>
        <div>
          <h1 class="text-3xl font-semibold tracking-tight" data-testid="task-detail-heading">{task.type}</h1>
          <p class="text-muted-foreground mt-1 text-sm"><code>{task.id}</code></p>
        </div>
      </div>
      <Button variant="outline" onclick={() => loadData()} disabled={loading}>
        <RefreshCw class="size-4" />
        Refresh
      </Button>
    </section>

    {#if task.error_message}
      <Alert variant="destructive" data-testid="task-detail-message">
        <AlertTitle>Last error</AlertTitle>
        <AlertDescription class="break-words whitespace-pre-wrap">{task.error_message}</AlertDescription>
      </Alert>
    {/if}

    <Card.Root>
      <Card.Header>
        <Card.Title>Task details</Card.Title>
        <Card.Description>Payloads and idempotency keys are intentionally omitted from this view.</Card.Description>
      </Card.Header>
      <Card.Content class="grid gap-4 text-sm md:grid-cols-2">
        <div><div class="text-muted-foreground">Status</div><div class="font-medium">{task.status}</div></div>
        <div><div class="text-muted-foreground">Type</div><div class="font-medium">{task.type}</div></div>
        <div><div class="text-muted-foreground">Attempts</div><div class="font-medium">{task.retry_count}{task.max_retries ? ` / ${task.max_retries}` : ''}</div></div>
        <div><div class="text-muted-foreground">Created</div><div class="font-medium">{formatTime(task.created_at)}</div></div>
        <div><div class="text-muted-foreground">Scheduled</div><div class="font-medium">{formatTime(task.scheduled_at)}</div></div>
        <div><div class="text-muted-foreground">Started</div><div class="font-medium">{formatTime(task.started_at)}</div></div>
        <div><div class="text-muted-foreground">Completed</div><div class="font-medium">{formatTime(task.completed_at)}</div></div>
        <div><div class="text-muted-foreground">Updated</div><div class="font-medium">{formatTime(task.updated_at)}</div></div>
        <div>
          <div class="text-muted-foreground">Instance</div>
          {#if task.instance_id}
            <a class="font-medium text-sky-700 hover:underline" href={`/instances/${task.instance_id}`}>{task.instance_id}</a>
          {:else}
            <div class="font-medium">-</div>
          {/if}
        </div>
        <div>
          <div class="text-muted-foreground">VPS</div>
          {#if task.group_id}
            <a class="font-medium text-sky-700 hover:underline" href={`/vps/${task.group_id}`}>{task.group_id}</a>
          {:else}
            <div class="font-medium">-</div>
          {/if}
        </div>
        <div><div class="text-muted-foreground">Host</div><div class="font-medium">{task.host_id || '-'}</div></div>
      </Card.Content>
    </Card.Root>
  {/if}
</div>
