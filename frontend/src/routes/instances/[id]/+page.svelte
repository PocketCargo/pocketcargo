<script lang="ts">
  import { onMount } from 'svelte';
  import { page } from '$app/stores';
  import {
    createManualBackup,
    deleteInstance,
    deleteInstanceEnv,
    fetchVPS,
    fetchImageCatalog,
    listInstanceReleases,
    stageInstanceImage,
    rollbackInstanceRelease,
    retryInstanceRelease,
    type CustomImage,
    type InstanceRelease,
    getInstance,
    getInstanceVersionFiles,
    isAuthInitialized,
    isLoggedIn,
    isRestorableBackupType,
    listInstanceDbGenerations,
    listInstanceBackups,
    listInstanceEnvs,
    listInstanceStorageSnapshots,
    publishInstanceVersion,
    purgeInstance,
    restartInstance,
    restoreInstance,
    setInstanceBackupMode,
    startInstance,
    stopInstance,
    submitInstanceVersion,
    updateInstance,
    updateInstanceCorsOrigins,
    upsertInstanceEnvs,
    type BackupMode,
    type Instance,
    type InstanceBackupSummary,
    type InstanceDbGenerationSummary,
    type InstanceEnvVariable,
    type InstanceStorageSnapshotSummary,
    type InstanceVersionFilesSummary,
    type RestoreSourceType,
    type VPS
  } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import { Badge } from '$lib/components/ui/badge';
  import * as Card from '$lib/components/ui/card';
  import * as Table from '$lib/components/ui/table';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Separator } from '$lib/components/ui/separator';
  import { Database, Logs, Play, RefreshCw, RotateCcw, Save, Server, Square, Trash2, Waypoints } from 'lucide-svelte';

  const instanceId = $page.params.id || '';

  let instance = $state<Instance | null>(null);
  let vps = $state<VPS | null>(null);
  let versions = $state<InstanceVersionFilesSummary | null>(null);
  let envs = $state<InstanceEnvVariable[]>([]);
  let backups = $state<InstanceBackupSummary[]>([]);
  let generations = $state<InstanceDbGenerationSummary[]>([]);
  let storageSnapshots = $state<InstanceStorageSnapshotSummary[]>([]);

  let loading = $state(true);
  let error = $state('');
  let actionLoading = $state(false);
  let saveLoading = $state(false);
  let backupLoading = $state(false);
  let restoreLoading = $state(false);

  let domainInput = $state('');
  let domainCertModeInput = $state('auto');
  let domainCertInput = $state('');
  let domainKeyInput = $state('');
  let clearOriginCertInput = $state(false);
  let corsInput = $state('');
  let backupModeInput = $state<BackupMode>('daily_full');
  let envKeyInput = $state('');
  let envValueInput = $state('');
  let envSecretInput = $state(false);
  let restoreSourceType = $state<RestoreSourceType>('daily_full');
  let restoreSourceInstanceInput = $state('');
  let restoreBackupIdInput = $state('');
  let restoreGenerationIdInput = $state('');
  let restoreTimestampInput = $state('');
  let images = $state<CustomImage[]>([]);
  let releases = $state<InstanceRelease[]>([]);
  let imageIdInput = $state('__current');
  let rollbackTarget = $state<InstanceRelease | null>(null);
  const availableImages = $derived(images.filter((image) => !instance?.image_name || instance.image_name === 'PocketBase (default)' || image.name === instance.image_name));
  const imageChange = $derived(Boolean(versions?.draft_version && instance && (versions.draft_version.image !== instance.image || versions.draft_version.image_name !== instance.image_name || versions.draft_version.image_version !== instance.image_version)));
  let message = $state('');

  function shortId(value: string, size = 10) {
    const normalized = String(value || '').trim();
    if (!normalized) return '-';
    return normalized.length > size ? normalized.slice(0, size) : normalized;
  }

  function formatDateTime(value: string) {
    if (!value) return '-';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return value;
    return date.toLocaleString();
  }

  function statusBadgeClass(status: string) {
    switch (status) {
      case 'running':
        return 'border-emerald-200 bg-emerald-50 text-emerald-700';
      case 'stopped':
        return 'border-zinc-200 bg-zinc-100 text-zinc-700';
      case 'migrating':
      case 'creating':
      case 'deleting':
        return 'border-amber-200 bg-amber-50 text-amber-700';
      case 'error':
        return 'border-red-200 bg-red-50 text-red-700';
      default:
        return 'border-sky-200 bg-sky-50 text-sky-700';
    }
  }

  async function refreshAll() {
    if (!instanceId) {
      error = 'No instance ID provided';
      return;
    }

    const loaded = await getInstance(instanceId);
    if (!loaded) {
      throw new Error('Instance not found');
    }
    instance = loaded;
    domainInput = loaded.domain || '';
    domainCertModeInput = loaded.domain_cert_mode || 'auto';
    domainCertInput = '';
    domainKeyInput = '';
    clearOriginCertInput = false;
    corsInput = (loaded.cors_origins || []).join(', ');
    backupModeInput = loaded.backup_mode || 'daily_full';

    const [versionInfo, envItems, backupItems, generationItems, storageSnapshotItems, vpsList, catalog, releaseItems] = await Promise.all([
      getInstanceVersionFiles(instanceId),
      listInstanceEnvs(instanceId),
      listInstanceBackups(instanceId, { limit: 20 }),
      listInstanceDbGenerations(instanceId, { limit: 20 }),
      listInstanceStorageSnapshots(instanceId, { limit: 20 }),
      fetchVPS(200),
      fetchImageCatalog(),
      listInstanceReleases(instanceId)
    ]);
    versions = versionInfo;
    images = catalog.items;
    releases = releaseItems;
    if (imageIdInput !== '__current' && imageIdInput !== '' && !images.some((image) => image.id === imageIdInput)) {
      imageIdInput = '__current';
    }
    envs = envItems;
    backups = backupItems;
    generations = generationItems;
    storageSnapshots = storageSnapshotItems;
    vps = vpsList.find((item) => item.group_id === loaded.group_id) || null;
  }

  onMount(async () => {
    if (!isAuthInitialized()) {
      await new Promise((resolve) => setTimeout(resolve, 80));
    }
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }

    loading = true;
    error = '';
    message = '';
    try {
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to load instance';
    } finally {
      loading = false;
    }
  });

  async function withAction(task: () => Promise<void>) {
    actionLoading = true;
    error = '';
    message = '';
    try {
      await task();
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Action failed';
    } finally {
      actionLoading = false;
    }
  }

  async function waitForInstanceStatus(id: string, wanted: string[], timeoutMs = 180000) {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const current = await getInstance(id);
      if (!current) throw new Error('Instance was removed while waiting for its task');
      instance = current;
      if (current.status === 'error') throw new Error(current.last_error_message || 'Instance action failed');
      if (wanted.includes(current.status)) return current;
      await new Promise((resolve) => setTimeout(resolve, 1500));
    }
    throw new Error('Timed out waiting for the instance task to finish');
  }

  async function waitForReleaseReady(id: string, timeoutMs = 180000) {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const current = await getInstance(id);
      if (!current) throw new Error('Instance was removed while waiting for release preparation');
      instance = current;
      if (current.status === 'error') throw new Error(current.last_error_message || 'Release preparation failed');
      if (current.release_prepared && current.container_id) return current;
      await new Promise((resolve) => setTimeout(resolve, 1500));
    }
    throw new Error('Timed out waiting for release preparation');
  }

  async function handleStart() {
    if (!instance) return;
    await withAction(async () => {
      await startInstance(instance.id);
      message = 'Start queued';
      await waitForInstanceStatus(instance.id, ['running']);
      message = 'Instance is running';
    });
  }

  async function handleRestart() {
    if (!instance) return;
    await withAction(async () => {
      await restartInstance(instance.id);
      message = 'Restart queued';
      await waitForInstanceStatus(instance.id, ['running']);
      message = 'Instance is running';
    });
  }

  async function handleStop() {
    if (!instance) return;
    await withAction(async () => {
      await stopInstance(instance.id);
      message = 'Stop queued';
      await waitForInstanceStatus(instance.id, ['stopped']);
      message = 'Instance is stopped';
    });
  }

  async function handleDelete() {
    if (!instance) return;
    if (!confirm('Delete this instance? A final backup will be queued by runtime policy.')) return;
    await withAction(async () => {
      await deleteInstance(instance.id);
      window.location.href = '/instances';
    });
  }

  async function handlePurge() {
    if (!instance) return;
    if (!confirm(`Permanently delete instance "${instance.name}" and all of its backups? This cannot be undone.`)) return;
    await withAction(async () => {
      await purgeInstance(instance.id, true);
      message = 'Permanent delete queued';
      for (let attempt = 0; attempt < 25; attempt += 1) {
        await new Promise((resolve) => setTimeout(resolve, 400));
        const current = await getInstance(instance!.id);
        if (!current) {
          window.location.href = '/instances';
          return;
        }
      }
      await refreshAll();
    });
  }

  async function handleSaveDomainAndCors() {
    if (!instance) return;
    saveLoading = true;
    error = '';
    message = '';
    try {
      const patch: Parameters<typeof updateInstance>[1] = {
        domain: domainInput.trim().toLowerCase(),
        domain_cert_mode: domainCertModeInput
      };
      const trimmedCert = domainCertInput.trim();
      const trimmedKey = domainKeyInput.trim();
      if (clearOriginCertInput) {
        patch.domain_tls_cert = '';
        patch.domain_tls_key = '';
      } else if (trimmedCert || trimmedKey) {
        patch.domain_tls_cert = trimmedCert;
        patch.domain_tls_key = trimmedKey;
      }
      await updateInstance(instance.id, patch);
      await updateInstanceCorsOrigins(instance.id, corsInput.trim());
      message = 'Domain, TLS, and CORS saved. Restart the instance to apply ingress changes.';
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to save settings';
    } finally {
      saveLoading = false;
    }
  }

  async function handleSaveBackupMode() {
    if (!instance) return;
    saveLoading = true;
    error = '';
    message = '';
    try {
      await setInstanceBackupMode(instance.id, backupModeInput);
      message = 'Backup mode updated';
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to save backup mode';
    } finally {
      saveLoading = false;
    }
  }

  async function handleAddEnv() {
    if (!instance) return;
    const key = envKeyInput.trim();
    if (!key) {
      error = 'Env key is required';
      return;
    }
    saveLoading = true;
    error = '';
    message = '';
    try {
      await upsertInstanceEnvs(instance.id, [{ key, value: envValueInput, is_secret: envSecretInput }]);
      envKeyInput = '';
      envValueInput = '';
      envSecretInput = false;
      message = 'Env updated';
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to update env';
    } finally {
      saveLoading = false;
    }
  }

  async function handleDeleteEnv(key: string) {
    if (!instance) return;
    if (!confirm(`Delete env key ${key}?`)) return;
    saveLoading = true;
    error = '';
    message = '';
    try {
      await deleteInstanceEnv(instance.id, key);
      message = 'Env deleted';
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to delete env';
    } finally {
      saveLoading = false;
    }
  }

  async function handleSubmitVersion() {
    if (!instance || !versions?.draft_version) return;
    await withAction(async () => {
      await submitInstanceVersion(instance.id, versions.draft_version!.id);
      message = 'Draft submitted';
    });
  }

  async function handlePublishVersion() {
    if (!instance || !versions?.draft_version) return;
    await withAction(async () => {
      const resp = await publishInstanceVersion(instance.id, versions.draft_version!.id);
      if (resp.warning) {
        message = `Draft published. ${resp.warning}`;
      } else if (resp.task_id && resp.runtime_action) {
        message = `Release queued (${resp.task_id}); waiting for preparation...`;
        await waitForReleaseReady(instance.id);
        message = 'Release prepared. Start the instance when ready.';
      } else {
        message = 'Draft published';
      }
    });
  }

  async function handleRetryRelease() {
    if (!instance?.current_version_id) return;
    await withAction(async () => {
      await retryInstanceRelease(instance!.id, instance!.current_version_id);
      message = 'Release preparation queued. Refresh after completion before starting.';
    });
  }

  async function handleStageImage() {
    if (!instance) return;
    await withAction(async () => {
      await stageInstanceImage(instance!.id, imageIdInput);
      message = 'Image saved to the draft. Stop the instance before publishing an image upgrade.';
    });
  }

  async function handleRollbackRelease() {
    if (!instance || !rollbackTarget) return;
    const target = rollbackTarget;
    await withAction(async () => {
      await rollbackInstanceRelease(instance!.id, target.id);
      rollbackTarget = null;
      message = 'Recovery queued. Refresh after completion, then start the instance.';
    });
  }

  async function handleManualBackup() {
    if (!instance) return;
    backupLoading = true;
    error = '';
    message = '';
    try {
      const resp = await createManualBackup(instance.id);
      message = `Manual backup queued: ${resp.task_id}`;
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to queue manual backup';
    } finally {
      backupLoading = false;
    }
  }

  function prepareRestoreFromBackup(item: InstanceBackupSummary) {
    if (!isRestorableBackupType(item.type)) return;
    restoreSourceType = item.type;
    restoreSourceInstanceInput = '';
    restoreBackupIdInput = item.id;
    restoreGenerationIdInput = '';
    restoreTimestampInput = '';
    message = `Restore form prefilled from backup ${item.id}`;
    error = '';
  }

  function prepareRestoreFromGeneration(item: InstanceDbGenerationSummary) {
    restoreSourceType = 'streaming';
    restoreSourceInstanceInput = '';
    restoreBackupIdInput = '';
    restoreGenerationIdInput = item.id;
    restoreTimestampInput = '';
    message = `Restore form prefilled from generation ${item.id}`;
    error = '';
  }

  async function handleQueueRestore() {
    if (!instance) return;
    if (instance.status !== 'stopped') {
      error = 'Instance must be stopped before restore';
      return;
    }

    const sourceInstance = restoreSourceInstanceInput.trim();
    const backupId = restoreBackupIdInput.trim();
    const generationId = restoreGenerationIdInput.trim();
    const restoreTimestamp = restoreTimestampInput.trim();

    if (restoreSourceType !== 'streaming' && !backupId) {
      error = `Backup ID is required for ${restoreSourceType} restore`;
      return;
    }
    if (restoreSourceType === 'streaming' && !generationId) {
      error = 'Generation ID is required for streaming restore';
      return;
    }

    const summary =
      restoreSourceType !== 'streaming'
        ? `Restore instance ${instance.name} from ${restoreSourceType} backup ${backupId}?`
        : `Restore instance ${instance.name} from generation ${generationId}?`;
    if (!confirm(summary)) return;

    restoreLoading = true;
    error = '';
    message = '';
    try {
      const resp = await restoreInstance(instance.id, {
        source_type: restoreSourceType,
        source_instance_id: sourceInstance,
        backup_id: backupId,
        source_generation_id: generationId,
        restore_timestamp: restoreTimestamp
      });
      message = `Restore queued: ${resp.task_id}`;
      await refreshAll();
    } catch (err) {
      error = err instanceof Error ? err.message : 'Failed to queue restore';
    } finally {
      restoreLoading = false;
    }
  }

</script>

<div class="mx-auto flex w-full max-w-7xl flex-col gap-6" data-testid="instance-detail-page">
  <a href="/instances" class="text-muted-foreground hover:text-foreground inline-flex w-fit items-center gap-2 text-sm transition-colors">
    <Waypoints class="size-4 rotate-180" />
    Back to Instances
  </a>

  {#if loading}
    <Card.Root>
      <Card.Content class="py-10 text-sm text-muted-foreground">Loading instance detail...</Card.Content>
    </Card.Root>
  {:else if instance}
    <section class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
      <div class="space-y-3">
        <Badge variant="outline" class={statusBadgeClass(instance.status)}>{instance.status}</Badge>
        <div>
          <h1 class="text-3xl font-semibold tracking-tight">{instance.name}</h1>
          <p class="text-muted-foreground mt-1 text-sm">
            <code>{instance.id}</code>
          </p>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <Button variant="outline" href={`/instances/${instance.id}/logs`} data-testid="instance-detail-logs-link">
          <Logs class="size-4" />
          Logs
        </Button>
        <Button variant="outline" onclick={refreshAll} data-testid="instance-detail-refresh">
          <RefreshCw class="size-4" />
          Refresh
        </Button>
      </div>
    </section>

    {#if error}
      <Alert variant="destructive" data-testid="instance-detail-error">
        <AlertTitle>Operation failed</AlertTitle>
        <AlertDescription>{error}</AlertDescription>
      </Alert>
    {/if}
    {#if message}
      <Alert data-testid="instance-detail-success">
        <AlertTitle>Success</AlertTitle>
        <AlertDescription>{message}</AlertDescription>
      </Alert>
    {/if}
    {#if instance.last_error_message}
      <Alert variant="destructive" data-testid="instance-runtime-error">
        <AlertTitle>Runtime task failed</AlertTitle>
        <AlertDescription>{instance.last_error_message}</AlertDescription>
      </Alert>
    {/if}

    <section class="grid gap-4 md:grid-cols-2 xl:grid-cols-5">
      <Card.Root>
        <Card.Header>
          <Card.Description>VPS</Card.Description>
          <Card.Title class="text-base">{vps?.name || instance.group_id}</Card.Title>
        </Card.Header>
      </Card.Root>
      <Card.Root>
        <Card.Header>
          <Card.Description>Backup mode</Card.Description>
          <Card.Title class="text-base">{instance.backup_mode}</Card.Title>
        </Card.Header>
      </Card.Root>
      <Card.Root>
        <Card.Header>
          <Card.Description>Current generation</Card.Description>
          <Card.Title class="text-base"><code>{shortId(instance.current_generation)}</code></Card.Title>
        </Card.Header>
      </Card.Root>
      <Card.Root>
        <Card.Header>
          <Card.Description>Backups</Card.Description>
          <Card.Title class="text-base">{backups.length}</Card.Title>
        </Card.Header>
      </Card.Root>
      <Card.Root>
        <Card.Header>
          <Card.Description>Storage snapshots</Card.Description>
          <Card.Title class="text-base">{storageSnapshots.length}</Card.Title>
        </Card.Header>
      </Card.Root>
    </section>

    <Card.Root>
      <Card.Header>
        <Card.Title>Lifecycle actions</Card.Title>
        <Card.Description>Start, restart, stop, and delete this instance.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-3">
        {#if instance.retention_state === 'deleted' || instance.status === 'deleted'}
          <Alert data-testid="instance-deleted-banner">
            <AlertTitle>Instance deleted</AlertTitle>
            <AlertDescription>
              This instance is soft-deleted and its retained backups remain until permanent deletion.
              {#if instance.backup_purge_after}
                Scheduled purge after {formatDateTime(instance.backup_purge_after)}.
              {/if}
            </AlertDescription>
          </Alert>
          <Button variant="destructive" onclick={handlePurge} disabled={actionLoading} data-testid="instance-action-purge">
            <Trash2 class="size-4" />
            Purge Permanently
          </Button>
        {:else}
          <div class="flex flex-wrap gap-2">
            <Button onclick={handleStart} disabled={actionLoading || instance.status !== 'stopped' || !instance.container_id || (!instance.release_prepared && !!instance.current_version_id)} data-testid="instance-action-start">
              <Play class="size-4" />
              Start
            </Button>
            <Button variant="outline" onclick={handleRestart} disabled={actionLoading || instance.status !== 'running' || (!instance.release_prepared && !!instance.current_version_id)} data-testid="instance-action-restart">
              <RefreshCw class="size-4" />
              Restart
            </Button>
            <Button variant="outline" onclick={handleStop} disabled={actionLoading || instance.status !== 'running'} data-testid="instance-action-stop">
              <Square class="size-4" />
              Stop
            </Button>
            <Button variant="destructive" onclick={handleDelete} disabled={actionLoading} data-testid="instance-action-delete">
              <Trash2 class="size-4" />
              Delete
            </Button>
          </div>
        {/if}
      </Card.Content>
    </Card.Root>

    {#if !instance.container_id && !instance.current_version_id}
      <Alert data-testid="instance-first-release-required">
        <AlertTitle>Publish the first release before starting</AlertTitle>
        <AlertDescription>Use Draft image → Save to Draft below, then click Publish Draft under Releases. Start becomes available after release preparation completes.</AlertDescription>
      </Alert>
    {/if}

    <Card.Root>
      <Card.Header>
        <Card.Title>Runtime settings</Card.Title>
        <Card.Description>Domain, ingress TLS, and CORS settings for this instance.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-4">
        <div class="space-y-2 rounded-xl border p-3" data-testid="instance-runtime-image">
          <p class="text-sm font-medium">{instance.image_name || 'PocketBase (installation default)'}{instance.image_version ? ` · ${instance.image_version}` : ''}</p>
          <p class="text-muted-foreground break-all font-mono text-xs">{instance.image_digest || instance.image || 'Uses the installation default image.'}</p>
          <p class="text-muted-foreground text-xs">The active release selects this image. Catalog changes do not update an existing release.</p>
        </div>
        {#if instance.default_domain}
          <div class="space-y-1 rounded-xl border p-3" data-testid="instance-default-domain">
            <p class="text-xs font-medium">Default domain</p>
            <p class="break-all font-mono text-sm">{instance.default_domain}</p>
            <p class="text-muted-foreground text-xs">Managed automatically with Cloudflare DNS-01. This record is removed when the instance is deleted.</p>
          </div>
        {/if}
        <div class="space-y-2">
          <Label for="instance-domain">Custom domain</Label>
          <Input id="instance-domain" bind:value={domainInput} placeholder="app.example.com" data-testid="instance-runtime-domain" />
          <p class="text-muted-foreground text-xs">
            {#if instance.domain_dns_managed}
              Cloudflare manages the A record for this domain. DNS-01 is available with or without Cloudflare Proxy (use Full (strict) when proxied).
            {:else}
              Point this domain to the VPS IP manually. Use HTTP-01 for DNS-only access, or upload a Cloudflare Origin Certificate for proxied access (Full (strict)).
            {/if}
          </p>
        </div>
        <div class="space-y-2">
          <Label for="instance-domain-cert-mode">Certificate mode</Label>
          <select
            id="instance-domain-cert-mode"
            bind:value={domainCertModeInput}
            data-testid="instance-runtime-domain-cert-mode"
            class="border-input bg-background ring-offset-background flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
          >
            <option value="auto">Auto (DNS-01 when managed, else Origin certificate if uploaded, else HTTP-01)</option>
            <option value="dns01">DNS-01 (Cloudflare token required)</option>
            <option value="http01">HTTP-01 (DNS-only direct access)</option>
            <option value="origin">Origin certificate (Cloudflare Proxy / Full strict)</option>
          </select>
          {#if instance.domain_cert_mode_effective}
            <p class="text-muted-foreground text-xs">Effective mode: <span class="font-mono">{instance.domain_cert_mode_effective}</span></p>
          {/if}
        </div>
        <div class="space-y-2 rounded-xl border p-3">
          <div class="flex items-center justify-between gap-2">
            <Label for="instance-domain-cert">Origin certificate</Label>
            {#if instance.domain_tls_configured}
              <Badge variant="secondary">Configured</Badge>
            {/if}
          </div>
          <textarea
            id="instance-domain-cert"
            bind:value={domainCertInput}
            rows="3"
            placeholder="-----BEGIN CERTIFICATE-----"
            data-testid="instance-runtime-domain-tls-cert"
            class="border-input bg-background ring-offset-background flex w-full rounded-md border px-3 py-2 font-mono text-xs focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
          ></textarea>
          <Label for="instance-domain-key">Origin certificate private key</Label>
          <textarea
            id="instance-domain-key"
            bind:value={domainKeyInput}
            rows="3"
            placeholder="-----BEGIN PRIVATE KEY-----"
            data-testid="instance-runtime-domain-tls-key"
            class="border-input bg-background ring-offset-background flex w-full rounded-md border px-3 py-2 font-mono text-xs focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
          ></textarea>
          <p class="text-muted-foreground text-xs">Paste a Cloudflare Origin Certificate and its private key. Existing values are never returned; leave both blank to keep them.</p>
          {#if instance.domain_tls_configured}
            <label class="flex items-center gap-2 text-xs">
              <input type="checkbox" bind:checked={clearOriginCertInput} data-testid="instance-runtime-domain-tls-clear" />
              Remove uploaded origin certificate
            </label>
          {/if}
        </div>
        <div class="space-y-2">
          <Label for="instance-cors">CORS origins</Label>
          <textarea
            id="instance-cors"
            bind:value={corsInput}
            rows="3"
            data-testid="instance-runtime-cors"
            class="border-input bg-background ring-offset-background flex w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
          ></textarea>
        </div>
        <p class="text-muted-foreground text-xs">Domain and certificate changes are applied the next time the instance starts or restarts.</p>
        <Button onclick={handleSaveDomainAndCors} disabled={saveLoading} data-testid="instance-runtime-save">
          <Save class="size-4" />
          Save Domain/CORS
        </Button>
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Title>Releases, Images, and Environment</Card.Title>
        <Card.Description>Publish an image, files, and environment together as a release.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-6">
        <section class="space-y-4">
          <h3 class="text-sm font-semibold">Releases</h3>
          <div class="grid gap-4 md:grid-cols-2">
            <div class="rounded-xl border p-3">
              <p class="text-muted-foreground text-xs">Current</p>
              <p class="mt-1 text-sm">
                {#if versions?.current_version}
                  v{versions.current_version.version_no} ({versions.current_version.status})
                  <span class="mt-2 block text-xs text-muted-foreground">{versions.current_version.image_name} {versions.current_version.image_version}</span>
                  <code class="mt-1 block break-all text-xs">{versions.current_version.image_digest || versions.current_version.image}</code>
                {:else}
                  -
                {/if}
              </p>
            </div>
            <div class="rounded-xl border p-3">
              <p class="text-muted-foreground text-xs">Draft</p>
              <p class="mt-1 text-sm">
                {#if versions?.draft_version}
                  v{versions.draft_version.version_no} ({versions.draft_version.status})
                  <span class="mt-2 block text-xs text-muted-foreground">{versions.draft_version.image_name} {versions.draft_version.image_version}</span>
                  <code class="mt-1 block break-all text-xs">{versions.draft_version.image_digest || versions.draft_version.image}</code>
                {:else}
                  no draft
                {/if}
              </p>
            </div>
          </div>
          {#if versions?.draft_version}
            <div class="flex flex-wrap gap-2">
              <Button variant="outline" onclick={handleSubmitVersion} disabled={actionLoading}>
                Submit Draft
              </Button>
              <Button onclick={handlePublishVersion} disabled={actionLoading || instance.status === 'migrating' || (imageChange && instance.status !== 'stopped' && instance.status !== 'error')} data-testid="instance-release-publish">
                Publish Draft
              </Button>
            </div>
          {:else}
            <div class="flex flex-wrap items-center gap-3">
              <Button disabled data-testid="instance-release-publish">Publish Draft</Button>
              <span class="text-muted-foreground text-sm">No draft yet. Use <strong>Draft image → Save to Draft</strong> below to create one.</span>
            </div>
          {/if}
        </section>

        <Separator />

        {#if !instance.release_prepared}
          <Alert variant="destructive">
            <AlertTitle>Release preparation is incomplete</AlertTitle>
            <AlertDescription>Start and restart are blocked until the release files and container configuration are ready. Refresh to check completion. If preparation failed, retry or restore an earlier release.</AlertDescription>
          </Alert>
          <Button variant="outline" onclick={handleRetryRelease} disabled={actionLoading || (instance.status !== 'stopped' && instance.status !== 'error')}>Retry Release Preparation</Button>
        {/if}

        <section class="space-y-4" data-testid="instance-release-image">
          <h3 class="text-sm font-semibold">Draft image</h3>
          <p class="text-muted-foreground text-sm">Choose a version of this application, then save it to the draft. Image upgrades require a stopped instance. A host-local database and attachment checkpoint is preserved before switching; start the instance after the release task completes.</p>
          <Label for="release-image">Application version</Label>
          <div class="flex flex-wrap gap-2">
            <select id="release-image" bind:value={imageIdInput} class="border-input bg-background h-10 max-w-full rounded-md border px-3 text-sm" data-testid="instance-release-image-select">
              <option value="__current">Keep current image</option>
              {#if !instance.image_name || instance.image_name === 'PocketBase (default)'}<option value="">PocketBase (installation default)</option>{/if}
              {#each availableImages as image}<option value={image.id}>{image.name} · {image.version}</option>{/each}
            </select>
            <Button variant="outline" onclick={handleStageImage} disabled={actionLoading || instance.status === 'migrating'} data-testid="instance-release-image-save">Save to Draft</Button>
          </div>
          <a href="/settings" class="text-sm underline">Manage custom images</a>
        </section>

        <Separator />

        <section class="space-y-4" data-testid="instance-release-history">
          <h3 class="text-sm font-semibold">Release history</h3>
          <p class="text-muted-foreground text-sm">Recovery restores the image, files, environment, database, and local attachments from the last checkpoint made when leaving that release. Writes made after that checkpoint will not be present. Checkpoints are kept on this host and follow release retention.</p>
          {#each releases.filter((release) => release.status === 'archived') as release (release.id)}
            <div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border p-3">
              <div class="min-w-0 flex-1">
                <p class="text-sm font-medium">v{release.version_no} · {release.image_name} {release.image_version}</p>
                <code class="mt-1 block break-all text-xs text-muted-foreground">{release.image_digest || release.image}</code>
                {#if !release.recovery_ready}<p class="mt-1 text-xs text-muted-foreground">No pre-upgrade recovery checkpoint.</p>{/if}
              </div>
              <Button variant="outline" disabled={actionLoading || !release.recovery_ready || (instance.status !== 'stopped' && instance.status !== 'error')} onclick={() => { rollbackTarget = release; }} aria-label={`Restore release ${release.version_no}`}>Restore Release</Button>
            </div>
          {:else}<p class="text-muted-foreground text-sm">No archived releases.</p>{/each}
          {#if rollbackTarget}
            <Alert>
              <AlertTitle>Restore release v{rollbackTarget.version_no}?</AlertTitle>
              <AlertDescription>This restores its checkpoint data as well as its image. Writes made after that checkpoint will not be present. The current stopped data is checkpointed before switching.</AlertDescription>
            </Alert>
            <div class="flex gap-2">
              <Button variant="destructive" onclick={handleRollbackRelease} disabled={actionLoading}>Restore Image and Data</Button>
              <Button variant="outline" onclick={() => { rollbackTarget = null; }} disabled={actionLoading}>Cancel</Button>
            </div>
          {/if}
        </section>

        <Separator />

        <section class="space-y-4">
          <h3 class="text-sm font-semibold">Version files</h3>
          <p class="text-muted-foreground text-sm">File upload/edit is CLI-only in core. UI only shows current and draft file lists.</p>

          <details class="group rounded-xl border p-4">
            <summary class="cursor-pointer list-none text-sm font-medium">Current version files</summary>
            <div class="mt-4">
              {#if !versions?.current_version || versions.current_version.files.length === 0}
                <p class="text-muted-foreground text-sm">No files in current version.</p>
              {:else}
                <Table.Root>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head>Kind</Table.Head>
                      <Table.Head>Path</Table.Head>
                      <Table.Head>SHA</Table.Head>
                      <Table.Head>Size</Table.Head>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {#each versions.current_version.files as file}
                      <Table.Row>
                        <Table.Cell>{file.kind}</Table.Cell>
                        <Table.Cell><code>{file.target_path || file.path}</code></Table.Cell>
                        <Table.Cell><code>{file.sha256.slice(0, 12)}</code></Table.Cell>
                        <Table.Cell>{file.size}</Table.Cell>
                      </Table.Row>
                    {/each}
                  </Table.Body>
                </Table.Root>
              {/if}
            </div>
          </details>

          <details class="group rounded-xl border p-4">
            <summary class="cursor-pointer list-none text-sm font-medium">Draft version files</summary>
            <div class="mt-4">
              {#if !versions?.draft_version || versions.draft_version.files.length === 0}
                <p class="text-muted-foreground text-sm">No files in draft version.</p>
              {:else}
                <Table.Root>
                  <Table.Header>
                    <Table.Row>
                      <Table.Head>Kind</Table.Head>
                      <Table.Head>Path</Table.Head>
                      <Table.Head>SHA</Table.Head>
                      <Table.Head>Size</Table.Head>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {#each versions.draft_version.files as file}
                      <Table.Row>
                        <Table.Cell>{file.kind}</Table.Cell>
                        <Table.Cell><code>{file.target_path || file.path}</code></Table.Cell>
                        <Table.Cell><code>{file.sha256.slice(0, 12)}</code></Table.Cell>
                        <Table.Cell>{file.size}</Table.Cell>
                      </Table.Row>
                    {/each}
                  </Table.Body>
                </Table.Root>
              {/if}
            </div>
          </details>
        </section>

        <Separator />

        <section class="space-y-4">
          <h3 class="text-sm font-semibold">Environment variables</h3>
          <form class="grid gap-3 md:grid-cols-[1fr_1fr_auto_auto]" data-testid="instance-env-form" onsubmit={(e) => { e.preventDefault(); handleAddEnv(); }}>
            <Input bind:value={envKeyInput} placeholder="KEY" data-testid="instance-env-key" />
            <Input bind:value={envValueInput} placeholder="Value" data-testid="instance-env-value" />
            <label class="text-muted-foreground inline-flex items-center gap-2 text-sm">
              <input type="checkbox" bind:checked={envSecretInput} data-testid="instance-env-secret" />
              Secret
            </label>
            <Button type="submit" disabled={saveLoading} data-testid="instance-env-set">Set Env</Button>
          </form>

          {#if envs.length === 0}
            <p class="text-muted-foreground text-sm" data-testid="instance-env-empty">No env vars.</p>
          {:else}
            <Table.Root data-testid="instance-env-table">
              <Table.Header>
                <Table.Row>
                  <Table.Head>Key</Table.Head>
                  <Table.Head>Value</Table.Head>
                  <Table.Head>Secret</Table.Head>
                  <Table.Head class="text-right">Action</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {#each envs as item}
                  <Table.Row data-testid={`instance-env-row-${item.key}`}>
                    <Table.Cell><code>{item.key}</code></Table.Cell>
                    <Table.Cell><code>{item.value}</code></Table.Cell>
                    <Table.Cell>{item.is_secret ? 'yes' : 'no'}</Table.Cell>
                    <Table.Cell class="text-right">
                      <Button size="sm" variant="destructive" onclick={() => handleDeleteEnv(item.key)} disabled={saveLoading} data-testid={`instance-env-delete-${item.key}`}>
                        Delete
                      </Button>
                    </Table.Cell>
                  </Table.Row>
                {/each}
              </Table.Body>
            </Table.Root>
          {/if}
        </section>
      </Card.Content>
    </Card.Root>

    <Card.Root>
      <Card.Header>
        <Card.Title>Data and Recovery</Card.Title>
        <Card.Description>Backup mode control, backup history, DB generations, and storage snapshots.</Card.Description>
      </Card.Header>
      <Card.Content class="space-y-4">
        <div class="space-y-2">
          <Label for="instance-backup-mode">Backup mode (stopped only)</Label>
          <div class="flex flex-wrap gap-2">
            <select
              id="instance-backup-mode"
              bind:value={backupModeInput}
              data-testid="instance-backup-mode-select"
              class="border-input bg-background ring-offset-background h-10 rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
            >
              <option value="daily_full">daily_full</option>
              <option value="streaming">streaming</option>
            </select>
            <Button variant="outline" onclick={handleSaveBackupMode} disabled={saveLoading || instance.status !== 'stopped'} data-testid="instance-backup-mode-save">
              <Database class="size-4" />
              Save Mode
            </Button>
          </div>
        </div>

        <Button variant="outline" onclick={handleManualBackup} disabled={backupLoading} data-testid="instance-backup-manual">
          <Server class="size-4" />
          Queue Manual Backup
        </Button>

        <Separator />

        <section class="space-y-4" data-testid="instance-restore-section">
          <div>
            <h3 class="text-sm font-semibold">Restore</h3>
            <p class="text-muted-foreground text-sm">Target instance must be stopped. Use a row below to prefill, or enter source IDs manually.</p>
          </div>

          <div class="grid gap-4 lg:grid-cols-2">
            <div class="space-y-2">
              <Label for="instance-restore-source-type">Source type</Label>
              <select
                id="instance-restore-source-type"
                bind:value={restoreSourceType}
                data-testid="instance-restore-source-type"
                class="border-input bg-background ring-offset-background h-10 rounded-md border px-3 py-2 text-sm focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2"
              >
                <option value="daily_full">daily_full</option>
                <option value="manual">manual</option>
                <option value="final_on_stop">final_on_stop</option>
                <option value="streaming">streaming</option>
              </select>
            </div>
            <div class="space-y-2">
              <Label for="instance-restore-source-instance">Source instance ID (optional)</Label>
              <Input
                id="instance-restore-source-instance"
                bind:value={restoreSourceInstanceInput}
                placeholder="Optional source instance id"
                data-testid="instance-restore-source-instance"
              />
            </div>
            <div class="space-y-2">
              <Label for="instance-restore-backup-id">Backup ID</Label>
              <Input
                id="instance-restore-backup-id"
                bind:value={restoreBackupIdInput}
                disabled={restoreSourceType === 'streaming'}
                placeholder="Required for backup restores"
                data-testid="instance-restore-backup-id"
              />
            </div>
            <div class="space-y-2">
              <Label for="instance-restore-generation-id">Generation ID</Label>
              <Input
                id="instance-restore-generation-id"
                bind:value={restoreGenerationIdInput}
                disabled={restoreSourceType !== 'streaming'}
                placeholder="Required for streaming"
                data-testid="instance-restore-generation-id"
              />
            </div>
            <div class="space-y-2 lg:col-span-2">
              <Label for="instance-restore-timestamp">Restore timestamp (optional, streaming only)</Label>
              <Input
                id="instance-restore-timestamp"
                bind:value={restoreTimestampInput}
                placeholder="RFC3339 timestamp"
                data-testid="instance-restore-timestamp"
              />
            </div>
          </div>

          <Button
            variant="outline"
            onclick={handleQueueRestore}
            disabled={restoreLoading || instance.status !== 'stopped'}
            data-testid="instance-restore-submit"
          >
            <RotateCcw class="size-4" />
            Queue Restore
          </Button>
        </section>

        <Separator />

        <section class="space-y-3" data-testid="instance-backups-section">
          <div class="flex items-center justify-between gap-3">
            <div>
              <h3 class="text-sm font-semibold">Backups</h3>
              <p class="text-muted-foreground text-sm">Manual, daily_full, and final backup records for this instance.</p>
            </div>
          </div>

          {#if backups.length === 0}
            <p class="text-muted-foreground text-sm">No backups yet.</p>
          {:else}
            <Table.Root>
              <Table.Header>
                <Table.Row>
                  <Table.Head>Type</Table.Head>
                  <Table.Head>Status</Table.Head>
                  <Table.Head>Generation</Table.Head>
                  <Table.Head>Snapshot</Table.Head>
                  <Table.Head>Size</Table.Head>
                  <Table.Head>Created</Table.Head>
                  <Table.Head class="text-right">Action</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {#each backups as item}
                  <Table.Row>
                    <Table.Cell>{item.type}</Table.Cell>
                    <Table.Cell>
                      <Badge variant="outline" class={statusBadgeClass(item.status)}>{item.status}</Badge>
                    </Table.Cell>
                    <Table.Cell><code>{shortId(item.db_generation)}</code></Table.Cell>
                    <Table.Cell><code>{shortId(item.storage_snapshot_id)}</code></Table.Cell>
                    <Table.Cell>{item.file_size}</Table.Cell>
                    <Table.Cell>{formatDateTime(item.created_at)}</Table.Cell>
                    <Table.Cell class="text-right">
                      <Button
                        size="sm"
                        variant="outline"
                        onclick={() => prepareRestoreFromBackup(item)}
                        disabled={item.status !== 'completed' || !isRestorableBackupType(item.type)}
                        data-testid={`instance-backup-use-${item.id}`}
                      >
                        Use
                      </Button>
                    </Table.Cell>
                  </Table.Row>
                {/each}
              </Table.Body>
            </Table.Root>
          {/if}
        </section>

        <Separator />

        <section class="space-y-3" data-testid="instance-generations-section">
          <div>
            <h3 class="text-sm font-semibold">DB generations</h3>
            <p class="text-muted-foreground text-sm">Restore creates a new generation. Current generation is highlighted here.</p>
          </div>

          {#if generations.length === 0}
            <p class="text-muted-foreground text-sm">No DB generations yet.</p>
          {:else}
            <Table.Root>
              <Table.Header>
                <Table.Row>
                  <Table.Head>No</Table.Head>
                  <Table.Head>Status</Table.Head>
                  <Table.Head>Source</Table.Head>
                  <Table.Head>Backup</Table.Head>
                  <Table.Head>Snapshot</Table.Head>
                  <Table.Head>Created</Table.Head>
                  <Table.Head class="text-right">Action</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {#each generations as item}
                  <Table.Row data-testid={`instance-generation-row-${item.id}`}>
                    <Table.Cell>
                      <div class="flex items-center gap-2">
                        <span>#{item.generation_no}</span>
                        {#if item.id === instance.current_generation}
                          <Badge variant="outline">current</Badge>
                        {/if}
                      </div>
                    </Table.Cell>
                    <Table.Cell>
                      <Badge variant="outline" class={statusBadgeClass(item.status)}>{item.status}</Badge>
                    </Table.Cell>
                    <Table.Cell>{item.source}</Table.Cell>
                    <Table.Cell><code>{shortId(item.base_backup_id)}</code></Table.Cell>
                    <Table.Cell><code>{shortId(item.storage_snapshot_id)}</code></Table.Cell>
                    <Table.Cell>{formatDateTime(item.created_at)}</Table.Cell>
                    <Table.Cell class="text-right">
                      <Button
                        size="sm"
                        variant="outline"
                        onclick={() => prepareRestoreFromGeneration(item)}
                        data-testid={`instance-generation-use-${item.id}`}
                      >
                        Use
                      </Button>
                    </Table.Cell>
                  </Table.Row>
                {/each}
              </Table.Body>
            </Table.Root>
          {/if}
        </section>

        <Separator />

        <section class="space-y-3" data-testid="instance-storage-snapshots-section">
          <div>
            <h3 class="text-sm font-semibold">Storage snapshots</h3>
            <p class="text-muted-foreground text-sm">Storage archive history associated with backup or restore operations.</p>
          </div>

          {#if storageSnapshots.length === 0}
            <p class="text-muted-foreground text-sm">No storage snapshots yet.</p>
          {:else}
            <Table.Root>
              <Table.Header>
                <Table.Row>
                  <Table.Head>No</Table.Head>
                  <Table.Head>Status</Table.Head>
                  <Table.Head>Source</Table.Head>
                  <Table.Head>Backup</Table.Head>
                  <Table.Head>Bucket</Table.Head>
                  <Table.Head>Created</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {#each storageSnapshots as item}
                  <Table.Row data-testid={`instance-storage-snapshot-row-${item.id}`}>
                    <Table.Cell>#{item.snapshot_no}</Table.Cell>
                    <Table.Cell>
                      <Badge variant="outline" class={statusBadgeClass(item.status)}>{item.status}</Badge>
                    </Table.Cell>
                    <Table.Cell>{item.source}</Table.Cell>
                    <Table.Cell><code>{shortId(item.backup_id)}</code></Table.Cell>
                    <Table.Cell>
                      <div class="flex flex-col">
                        <span>{item.bucket || '-'}</span>
                        {#if item.object_prefix}
                          <code class="text-muted-foreground text-xs">{item.object_prefix}</code>
                        {/if}
                      </div>
                    </Table.Cell>
                    <Table.Cell>{formatDateTime(item.created_at)}</Table.Cell>
                  </Table.Row>
                {/each}
              </Table.Body>
            </Table.Root>
          {/if}
        </section>
      </Card.Content>
    </Card.Root>
  {:else}
    <Alert variant="destructive">
      <AlertTitle>Instance not found</AlertTitle>
      <AlertDescription>Check the instance ID and retry.</AlertDescription>
    </Alert>
  {/if}
</div>
