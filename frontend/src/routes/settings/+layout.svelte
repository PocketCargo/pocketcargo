<script lang="ts">
  import { page } from '$app/stores';

  let { children } = $props();
  const tabs = [
    { href: '/settings', label: 'Images' },
    { href: '/settings/configuration', label: 'Configuration' }
  ];
</script>

<div class="mx-auto mb-4 flex w-full max-w-6xl gap-2 border-b">
  {#each tabs as tab}
    <a
      href={tab.href}
      class={[
        '-mb-px border-b-2 px-3 py-2 text-sm font-medium transition-colors',
        $page.url.pathname === tab.href || (tab.href !== '/settings' && $page.url.pathname.startsWith(tab.href + '/'))
          ? 'border-primary text-foreground'
          : 'text-muted-foreground hover:text-foreground border-transparent'
      ]}
      data-testid={`settings-tab-${tab.label.toLowerCase()}`}
    >
      {tab.label}
    </a>
  {/each}
</div>

{@render children()}
