<script lang="ts">
  import '../app.css';
  import { onMount } from 'svelte';
  import { page } from '$app/stores';
  import { initAuth, logout } from '$lib/api';
  import { loadCapabilities } from '$lib/stores/capabilities';
  import { cn } from '$lib/utils';
  import { Activity, Boxes, LogOut, Menu, Package2, Server, Settings, X } from 'lucide-svelte';

  let { children } = $props();
  let sidebarOpen = $state(false);

  const navItems = [
    { href: '/vps', label: 'VPS', testId: 'nav-vps', icon: Server },
    { href: '/instances', label: 'Instances', testId: 'nav-instances', icon: Boxes },
    { href: '/tasks', label: 'Tasks', testId: 'nav-tasks', icon: Activity },
    { href: '/settings', label: 'Settings', testId: 'nav-settings', icon: Settings }
  ];

  onMount(() => {
    initAuth();
    // Public endpoint — runs alongside auth init regardless of login state
    // so the login / welcome pages can also reflect edition-specific copy.
    loadCapabilities();
  });

  function handleLogout() {
    logout();
    window.location.href = '/login';
  }

  function closeSidebar() {
    sidebarOpen = false;
  }

  function isAuthlessRoute(pathname: string) {
    return pathname === '/' || pathname === '/login' || pathname === '/cli-login';
  }
</script>

{#if isAuthlessRoute($page.url.pathname)}
  <div class="min-h-screen bg-[radial-gradient(circle_at_top,_hsl(var(--color-primary-foreground))_0%,_var(--color-background)_38%,_var(--color-muted)_100%)]">
    {@render children()}
  </div>
{:else}
  <div class="min-h-screen bg-muted/40">
    <div class="grid min-h-screen lg:grid-cols-[248px_1fr]">
      {#if sidebarOpen}
        <button
          type="button"
          class="fixed inset-0 z-40 bg-black/50 lg:hidden"
          aria-label="Close navigation overlay"
          onclick={closeSidebar}
        ></button>
      {/if}

      <aside
        class={cn(
          'border-border/70 bg-sidebar/95 supports-[backdrop-filter]:bg-sidebar/80 fixed inset-y-0 left-0 z-50 w-[248px] border-r backdrop-blur transition-transform lg:static lg:z-auto lg:w-auto lg:translate-x-0',
          sidebarOpen ? 'translate-x-0' : '-translate-x-full'
        )}
      >
        <div class="flex h-full flex-col">
          <div class="border-border/70 flex items-center gap-3 border-b px-5 py-5">
            <div class="bg-primary text-primary-foreground flex size-10 items-center justify-center rounded-2xl">
              <Package2 class="size-5" />
            </div>
            <div>
              <p class="text-sm font-semibold tracking-tight">PocketCargo</p>
              <p class="text-muted-foreground text-xs">PocketBase control plane</p>
            </div>
          </div>

          <nav class="flex-1 space-y-1 px-3 py-4" data-testid="app-nav">
            {#each navItems as item}
              <a
                href={item.href}
                data-testid={item.testId}
                onclick={closeSidebar}
                class={cn(
                  'text-muted-foreground hover:bg-accent hover:text-accent-foreground flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition-colors',
                  $page.url.pathname.startsWith(item.href) && 'bg-accent text-accent-foreground'
                )}
              >
                <item.icon class="size-4" />
                <span>{item.label}</span>
              </a>
            {/each}
          </nav>

          <div class="border-border/70 border-t p-3">
            <button
              onclick={handleLogout}
              data-testid="nav-logout"
              class="text-muted-foreground hover:bg-accent hover:text-accent-foreground flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition-colors"
            >
              <LogOut class="size-4" />
              <span>Logout</span>
            </button>
          </div>
        </div>
      </aside>

      <main class="min-w-0">
        <div class="mx-auto flex min-h-screen w-full max-w-7xl flex-col px-4 py-6 sm:px-6 lg:px-8">
          <div class="mb-4 flex items-center justify-between lg:hidden">
            <div class="flex items-center gap-3">
              <div class="bg-primary text-primary-foreground flex size-9 items-center justify-center rounded-2xl">
                <Package2 class="size-4" />
              </div>
              <div>
                <p class="text-sm font-semibold tracking-tight">PocketCargo</p>
                <p class="text-muted-foreground text-xs">PocketBase control plane</p>
              </div>
            </div>
            <button
              type="button"
              class="border-input bg-background text-foreground inline-flex size-10 items-center justify-center rounded-xl border"
              aria-label={sidebarOpen ? 'Close navigation' : 'Open navigation'}
              data-testid="nav-toggle"
              onclick={() => (sidebarOpen = !sidebarOpen)}
            >
              {#if sidebarOpen}
                <X class="size-4" />
              {:else}
                <Menu class="size-4" />
              {/if}
            </button>
          </div>
          {@render children()}
        </div>
      </main>
    </div>
  </div>
{/if}
