<script lang="ts">
  import { onMount } from 'svelte';
  import { page } from '$app/stores';
  import {
    fetchSettingsConfig,
    isLoggedIn,
    saveSettingsConfig,
    type SettingField,
    type SettingGroup
  } from '$lib/api';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Save } from 'lucide-svelte';

  let groups = $state<SettingGroup[]>([]);
  let items = $state<SettingField[]>([]);
  let values = $state<Record<string, string>>({});
  let secretValues = $state<Record<string, string>>({});
  let cleared = $state<Record<string, boolean>>({});
  let loaded = $state(false);
  let busy = $state(false);
  let error = $state('');
  let message = $state('');
  const section = $derived($page.params.section ?? '');
  const currentGroup = $derived(groups.find((group) => group.key === section));
  const currentFields = $derived(currentGroup ? fieldsFor(currentGroup.key) : []);

  onMount(() => {
    if (!isLoggedIn()) {
      window.location.href = '/login';
      return;
    }
    load();
  });

  function resetForm(data: { items: SettingField[] }) {
    const nextValues: Record<string, string> = {};
    const nextSecrets: Record<string, string> = {};
    const nextCleared: Record<string, boolean> = {};
    for (const field of data.items) {
      if (field.secret) {
        nextSecrets[field.key] = '';
      } else {
        nextValues[field.key] = field.value ?? '';
      }
      nextCleared[field.key] = false;
    }
    values = nextValues;
    secretValues = nextSecrets;
    cleared = nextCleared;
  }

  async function load() {
    error = '';
    try {
      const data = await fetchSettingsConfig();
      groups = data.groups;
      items = data.items;
      resetForm(data);
      loaded = true;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load settings';
    }
  }

  function fieldsFor(group: string) {
    return items.filter((item) => item.group === group);
  }

  function updateValue(key: string, value: string) {
    values[key] = value;
  }

  function updateSecret(key: string, value: string) {
    secretValues[key] = value;
    if (value !== '') cleared[key] = false;
  }

  function sourceLabel(source: string) {
    if (source === 'database') return 'Saved';
    if (source === 'environment') return 'Environment';
    return 'Default';
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    error = '';
    message = '';
    try {
      const payloadValues: Record<string, string> = {};
      const clear: string[] = [];
      for (const field of items) {
        if (field.secret) {
          if (cleared[field.key]) {
            clear.push(field.key);
            continue;
          }
          const next = (secretValues[field.key] ?? '').trim();
          if (next !== '') payloadValues[field.key] = next;
        } else {
          const current = values[field.key] ?? '';
          if (current !== (field.value ?? '')) payloadValues[field.key] = current;
        }
      }
      const data = await saveSettingsConfig({ values: payloadValues, clear });
      groups = data.groups;
      items = data.items;
      resetForm(data);
      message = 'Settings saved. Secrets are encrypted before being stored.';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to save settings';
    } finally {
      busy = false;
    }
  }
</script>

<div class="mx-auto flex w-full max-w-6xl flex-col gap-6" data-testid="settings-configuration-page">
  <div>
    <h1 class="text-3xl font-semibold tracking-tight">Configuration</h1>
    <p class="text-muted-foreground mt-2 text-sm">Installation settings are stored in the control-plane database. Secret values are encrypted at rest and are never returned by the API.</p>
  </div>

  {#if error}
    <Alert variant="destructive" data-testid="settings-configuration-error">
      <AlertTitle>Unable to update configuration</AlertTitle>
      <AlertDescription>{error}</AlertDescription>
    </Alert>
    {#if !loaded}<Button variant="outline" onclick={load}>Retry</Button>{/if}
  {/if}
  {#if message}
    <div role="status" class="rounded-xl border border-emerald-200 bg-emerald-50 p-4 text-sm text-emerald-900" data-testid="settings-configuration-success">{message}</div>
  {/if}

  {#if !loaded && !error}
    <p class="text-muted-foreground text-sm" role="status">Loading configuration...</p>
  {:else if loaded}
    <div class="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)]">
      <aside class="h-fit rounded-xl border p-2" data-testid="settings-configuration-nav">
        <nav class="space-y-1">
          {#each groups as group (group.key)}
            <a
              href={`/settings/configuration/${group.key}`}
              class={[
                'flex items-center rounded-lg px-3 py-2 text-sm font-medium transition-colors',
                section === group.key
                  ? 'bg-accent text-accent-foreground'
                  : 'text-muted-foreground hover:bg-accent hover:text-accent-foreground'
              ]}
              data-testid={`settings-configuration-nav-${group.key}`}
            >
              {group.label}
            </a>
          {/each}
        </nav>
      </aside>

      <div class="min-w-0">
        {#if currentGroup}
          <form onsubmit={save} class="space-y-6" data-testid="settings-configuration-form">
            <div class="bg-background/95 sticky top-0 z-10 flex items-center justify-end gap-3 py-2 backdrop-blur" data-testid="settings-configuration-top-actions">
              <Button type="submit" disabled={busy} data-testid="settings-configuration-save-top">
                <Save class="size-4" />{busy ? 'Saving...' : 'Save configuration'}
              </Button>
            </div>

            <Card.Root>
              <Card.Header>
                <Card.Title>{currentGroup.label}</Card.Title>
                <Card.Description>{currentGroup.description}</Card.Description>
              </Card.Header>
              <Card.Content class="grid gap-5 lg:grid-cols-2">
                {#each currentFields as field (field.key)}
                  <div class={`space-y-2 ${field.kind === 'textarea' ? 'lg:col-span-2' : ''}`} data-testid={`setting-${field.key}`}>
                    <div class="flex flex-wrap items-center gap-2">
                      <Label for={`setting-${field.key}`}>{field.label}</Label>
                      <span class="text-muted-foreground rounded-full border px-2 py-0.5 text-[10px] uppercase tracking-wide">{sourceLabel(field.source)}</span>
                      {#if field.secret}
                        <span class={field.configured ? 'rounded-full bg-emerald-100 px-2 py-0.5 text-[10px] font-medium text-emerald-800' : 'rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground'}>
                          {field.configured ? 'Configured' : 'Not set'}
                        </span>
                      {/if}
                    </div>
                    {#if field.kind === 'secret'}
                      <Input
                        id={`setting-${field.key}`}
                        type="password"
                        autocomplete="new-password"
                        value={secretValues[field.key] ?? ''}
                        placeholder={field.configured ? 'Leave blank to keep current value' : (field.placeholder || 'Enter secret value')}
                        disabled={busy || cleared[field.key]}
                        oninput={(event) => updateSecret(field.key, event.currentTarget.value)}
                      />
                      {#if field.configured}
                        <label class="text-muted-foreground flex items-center gap-2 text-xs">
                          <input
                            type="checkbox"
                            checked={cleared[field.key] ?? false}
                            disabled={busy}
                            onchange={(event) => {
                              cleared[field.key] = event.currentTarget.checked;
                              if (event.currentTarget.checked) secretValues[field.key] = '';
                            }}
                          />
                          Clear stored value
                        </label>
                      {/if}
                    {:else if field.kind === 'select'}
                      <select
                        id={`setting-${field.key}`}
                        class="border-input bg-background ring-offset-background focus-visible:ring-ring flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-2 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50"
                        value={values[field.key] ?? ''}
                        disabled={busy}
                        onchange={(event) => updateValue(field.key, event.currentTarget.value)}
                      >
                        {#each field.options ?? [] as option}
                          <option value={option}>{option}</option>
                        {/each}
                      </select>
                    {:else if field.kind === 'bool'}
                      <select
                        id={`setting-${field.key}`}
                        class="border-input bg-background ring-offset-background focus-visible:ring-ring flex h-10 w-full rounded-md border px-3 py-2 text-sm focus-visible:ring-2 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50"
                        value={values[field.key] === 'true' ? 'true' : 'false'}
                        disabled={busy}
                        onchange={(event) => updateValue(field.key, event.currentTarget.value)}
                      >
                        <option value="true">Enabled</option>
                        <option value="false">Disabled</option>
                      </select>
                    {:else if field.kind === 'int'}
                      <Input
                        id={`setting-${field.key}`}
                        type="number"
                        min="0"
                        value={values[field.key] ?? ''}
                        placeholder={field.default ?? ''}
                        disabled={busy}
                        oninput={(event) => updateValue(field.key, event.currentTarget.value)}
                      />
                    {:else if field.kind === 'textarea'}
                      <textarea
                        id={`setting-${field.key}`}
                        rows="5"
                        class="border-input bg-background ring-offset-background focus-visible:ring-ring flex w-full rounded-md border px-3 py-2 font-mono text-sm focus-visible:ring-2 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50"
                        value={values[field.key] ?? ''}
                        placeholder={field.placeholder || field.default || ''}
                        disabled={busy}
                        oninput={(event) => updateValue(field.key, event.currentTarget.value)}
                      ></textarea>
                    {:else}
                      <Input
                        id={`setting-${field.key}`}
                        type="text"
                        value={values[field.key] ?? ''}
                        placeholder={field.placeholder || field.default || ''}
                        disabled={busy}
                        oninput={(event) => updateValue(field.key, event.currentTarget.value)}
                      />
                    {/if}
                    <p class="text-muted-foreground text-xs">{field.description}</p>
                  </div>
                {/each}
              </Card.Content>
            </Card.Root>

            <div class="flex items-center justify-end gap-3">
              <Button type="submit" disabled={busy} data-testid="settings-configuration-save">
                <Save class="size-4" />{busy ? 'Saving...' : 'Save configuration'}
              </Button>
            </div>
          </form>
        {:else}
          <Card.Root>
            <Card.Header>
              <Card.Title>Configuration section not found</Card.Title>
              <Card.Description>The requested settings section does not exist.</Card.Description>
            </Card.Header>
            <Card.Content>
              <Button href={`/settings/configuration/${groups[0]?.key ?? 'dns'}`}>Open {groups[0]?.label ?? 'DNS'}</Button>
            </Card.Content>
          </Card.Root>
        {/if}
      </div>
    </div>
  {/if}
</div>
