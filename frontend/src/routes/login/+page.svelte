<script lang="ts">
  import { login } from '$lib/api';
  import { capabilities } from '$lib/stores/capabilities';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Lock, ShieldCheck } from 'lucide-svelte';

  let email = $state('');
  let password = $state('');
  let error = $state('');
  let loading = $state(false);

  async function handleLogin(event: Event) {
    event.preventDefault();
    error = '';
    loading = true;

    try {
      await login(email, password);
      window.location.href = '/vps';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Login failed';
    } finally {
      loading = false;
    }
  }
</script>

<div class="flex min-h-screen items-center justify-center px-4 py-10" data-testid="login-page">
  <div class="grid w-full max-w-5xl gap-8 lg:grid-cols-[1.1fr_minmax(360px,420px)]">
    <div class="hidden flex-col justify-between rounded-[2rem] border border-white/50 bg-white/60 p-8 shadow-[0_20px_80px_rgba(15,23,42,0.08)] backdrop-blur lg:flex">
      <div class="space-y-6">
        <div class="bg-primary/10 text-primary flex size-12 items-center justify-center rounded-2xl">
          <ShieldCheck class="size-6" />
        </div>
        <div class="space-y-3">
          <p class="text-sm font-medium uppercase tracking-[0.2em] text-sky-700">PocketCargo</p>
          <h1 class="text-4xl font-semibold tracking-tight text-slate-950">Operate PocketBase with one binary.</h1>
          <p class="max-w-xl text-sm leading-6 text-slate-600">
            Manage VPS bootstrap, instance lifecycle, artifact publish, and backup operations from one control plane.
          </p>
        </div>
      </div>

      <div class="grid gap-3 text-sm text-slate-600">
        <div class="rounded-2xl border border-slate-200/70 bg-white/80 p-4">
          {#if $capabilities.provider_host_create}
            Manage multiple hosts and provision cloud servers without leaving the control plane.
          {:else if $capabilities.multi_host}
            Manage multiple hosts and groups with one control plane and many managed instances.
          {:else}
            One host/group VPS and multiple managed instances per control plane.
          {/if}
        </div>
        <div class="rounded-2xl border border-slate-200/70 bg-white/80 p-4">
          Runtime actions, env/version publish, logs, and backups are all available in this panel.
        </div>
      </div>
    </div>

    <Card.Root class="border-white/60 bg-white/85 shadow-[0_20px_80px_rgba(15,23,42,0.12)] backdrop-blur">
      <Card.Header class="space-y-4">
        <div class="bg-primary/10 text-primary flex size-12 items-center justify-center rounded-2xl">
          <Lock class="size-5" />
        </div>
        <div class="space-y-1">
          <Card.Title class="text-3xl tracking-tight" data-testid="login-heading">Login</Card.Title>
          <Card.Description>
            Sign in with your PocketBase users account.
          </Card.Description>
        </div>
      </Card.Header>
      <Card.Content>
        <form class="space-y-5" onsubmit={handleLogin} data-testid="login-form">
          {#if error}
            <Alert variant="destructive" data-testid="login-error">
              <AlertTitle>Login failed</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          {/if}

          <div class="space-y-2">
            <Label for="login-email">Email</Label>
            <Input
              id="login-email"
              type="email"
              bind:value={email}
              required
              autocomplete="email"
              data-testid="login-email"
            />
          </div>

          <div class="space-y-2">
            <Label for="login-password">Password</Label>
            <Input
              id="login-password"
              type="password"
              bind:value={password}
              required
              autocomplete="current-password"
              data-testid="login-password"
            />
          </div>

          <Button type="submit" class="w-full" disabled={loading} data-testid="login-submit">
            {loading ? 'Logging in...' : 'Login'}
          </Button>
        </form>
      </Card.Content>
    </Card.Root>
  </div>
</div>
