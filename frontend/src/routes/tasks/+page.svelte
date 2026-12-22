<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { fetchTasks, isAuthInitialized, isLoggedIn, type Task } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import * as Table from '$lib/components/ui/table';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Activity, RefreshCw } from 'lucide-svelte';

  const statuses = ['', 'pending', 'running', 'succeeded', 'failed'];
  const taskTypes = [
    '',
    'provision_host',
    'upgrade_agent',
    'start_instance',
    'restart_instance',
    'stop_instance',
    'destroy_instance',
    'purge_instance',
    'backup_manual',
    'daily_full_backup',
    'restore_instance_db',
    'sync_instance_backup_mode',
    'final_backup',
    'destroy_group',
    'prune_db_generation',
    'update_dns',
    'publish_version',
    'prune_old_versions'
  ];

  let tasks = $state<Task[]>([]);
  let loading = $state(true);
  let error = $state('');
  let statusFilter = $state('');
  let typeFilter = $state('');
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

  function hasActiveTask() {
    return tasks.some((task) => task.status === 'pending' || task.status === 'running');
  }

  async function loadData(silent = false) {
    if (!silent) {
      loading = true;
      error = '';
    }
    try {
      tasks = await fetchTasks({
        status: statusFilter,
        type: typeFilter,
        limit: 200
      });
    } catch (err) {
      if (!silent) {
        error = err instanceof Error ? err.message : 'Failed to load tasks';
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
      if (hasActiveTask()) {
        loadData(true);
      }
    }, 3000);
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
  });
</script>

<div class="mx-auto flex w-full max-w-7xl flex-col gap-6" data-testid="tasks-page">
  <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
    <div class="space-y-3">
      <Badge variant="outline" class="border-sky-200 bg-sky-50 text-sky-700">Observability</Badge>
      <div>
        <h1 class="text-3xl font-semibold tracking-tight" data-testid="tasks-heading">Tasks</h1>
        <p class="text-muted-foreground mt-1 max-w-2xl text-sm">
          Inspect queued, running, and completed control-plane operations. Task payloads are never exposed here.
        </p>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <select
        class="border-input bg-background h-10 rounded-md border px-3 text-sm"
        bind:value={statusFilter}
        onchange={() => loadData()}
        data-testid="tasks-status-filter"
        aria-label="Filter tasks by status"
      >
        {#each statuses as status}
          <option value={status}>{status === '' ? 'All statuses' : status}</option>
        {/each}
      </select>
      <select
        class="border-input bg-background h-10 rounded-md border px-3 text-sm"
        bind:value={typeFilter}
        onchange={() => loadData()}
        data-testid="tasks-type-filter"
        aria-label="Filter tasks by type"
      >
        {#each taskTypes as taskType}
          <option value={taskType}>{taskType === '' ? 'All types' : taskType}</option>
        {/each}
      </select>
      <Button variant="outline" onclick={() => loadData()} disabled={loading} data-testid="tasks-refresh">
        <RefreshCw class={loading ? 'size-4 animate-spin' : 'size-4'} />
        Refresh
      </Button>
    </div>
  </section>

  {#if error}
    <Alert variant="destructive" data-testid="tasks-error">
      <AlertTitle>Failed to load tasks</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
  {/if}

  {#if loading}
    <Card.Root>
      <Card.Content class="text-muted-foreground py-10 text-sm" data-testid="tasks-loading">
        Loading tasks...
      </Card.Content>
    </Card.Root>
  {:else if tasks.length === 0}
    <Card.Root>
      <Card.Content class="py-10" data-testid="tasks-empty">
        <div class="flex items-center gap-3">
          <Activity class="text-muted-foreground size-5" />
          <div>
            <h2 class="text-lg font-semibold">No tasks found</h2>
            <p class="text-muted-foreground text-sm">Adjust the filters or trigger an operation.</p>
          </div>
        </div>
      </Card.Content>
    </Card.Root>
  {:else}
    <Card.Root>
      <Card.Header>
        <Card.Title>Task activity</Card.Title>
        <Card.Description>Most recent first. Select a task to inspect its error and timing details.</Card.Description>
      </Card.Header>
      <Card.Content>
        <Table.Root data-testid="tasks-table">
          <Table.Header>
            <Table.Row>
              <Table.Head>Task</Table.Head>
              <Table.Head>Status</Table.Head>
              <Table.Head>Resource</Table.Head>
              <Table.Head>Attempts</Table.Head>
              <Table.Head>Created</Table.Head>
              <Table.Head>Completed</Table.Head>
              <Table.Head>Error</Table.Head>
              <Table.Head class="text-right">Action</Table.Head>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {#each tasks as task}
              <Table.Row data-testid={`task-row-${task.id}`}>
                <Table.Cell>
                  <div class="flex flex-col gap-1">
                    <span class="font-medium">{task.type}</span>
                    <span class="text-muted-foreground text-xs"><code>{task.id}</code></span>
                  </div>
                </Table.Cell>
                <Table.Cell>
                  <Badge variant="outline" class={statusBadgeClass(task.status)}>{task.status}</Badge>
                </Table.Cell>
                <Table.Cell>
                  <div class="flex flex-col gap-1 text-xs">
                    {#if task.instance_id}
                      <a class="text-sky-700 hover:underline" href={`/instances/${task.instance_id}`}>instance {task.instance_id}</a>
                    {/if}
                    {#if task.group_id}
                      <a class="text-sky-700 hover:underline" href={`/vps/${task.group_id}`}>VPS {task.group_id}</a>
                    {/if}
                    {#if task.host_id}
                      <span class="text-muted-foreground">host {task.host_id}</span>
                    {/if}
                  </div>
                </Table.Cell>
                <Table.Cell>{task.retry_count}{task.max_retries ? ` / ${task.max_retries}` : ''}</Table.Cell>
                <Table.Cell>{formatTime(task.created_at)}</Table.Cell>
                <Table.Cell>{formatTime(task.completed_at)}</Table.Cell>
                <Table.Cell class="max-w-[240px] truncate" title={task.error_message}>{task.error_message || '-'}</Table.Cell>
                <Table.Cell class="text-right">
                  <Button size="sm" variant="outline" href={`/tasks/${task.id}`}>View</Button>
                </Table.Cell>
              </Table.Row>
            {/each}
          </Table.Body>
        </Table.Root>
      </Card.Content>
    </Card.Root>
  {/if}
</div>
