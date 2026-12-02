<script lang="ts">
  import { onMount } from 'svelte';
  import { approveCliAuth, isLoggedIn, listAuthProviders, login, loginWithOAuth, type AuthProviderInfo } from '$lib/api';
  import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
  import { Button } from '$lib/components/ui/button';
  import * as Card from '$lib/components/ui/card';
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import { CheckCircle2, KeyRound, Link2, LoaderCircle } from 'lucide-svelte';

  let sessionId = $state('');
  let userCode = $state('');
  let email = $state('');
  let password = $state('');
  let providers = $state<AuthProviderInfo[]>([]);
  let loadingProviders = $state(true);
  let loadingPassword = $state(false);
  let loadingApprove = $state(false);
  let status = $state<'idle' | 'auth_required' | 'approving' | 'approved' | 'error'>('idle');
  let message = $state('');
  let error = $state('');

  function readParams() {
    const query = new URLSearchParams(window.location.search);
    sessionId = (query.get('session_id') || '').trim();
    userCode = (query.get('user_code') || '').trim().toUpperCase();
  }

  async function approve() {
    if (!sessionId || !userCode) {
      status = 'error';
      error = 'Missing session_id or user_code in URL.';
      return;
    }

    loadingApprove = true;
    status = 'approving';
    error = '';
    message = '';

    try {
      await approveCliAuth(sessionId, userCode);
      status = 'approved';
      message = 'CLI login approved. You can return to your terminal.';
    } catch (err) {
      status = 'error';
      error = err instanceof Error ? err.message : 'Failed to approve CLI login.';
    } finally {
      loadingApprove = false;
    }
  }

  async function handlePasswordLogin(event: Event) {
    event.preventDefault();
    loadingPassword = true;
    error = '';
    try {
      await login(email, password);
      await approve();
    } catch (err) {
      status = 'error';
      error = err instanceof Error ? err.message : 'Login failed.';
    } finally {
      loadingPassword = false;
    }
  }

  async function handleOAuthLogin(provider: string) {
    error = '';
    try {
      await loginWithOAuth(provider);
      await approve();
    } catch (err) {
      status = 'error';
      error = err instanceof Error ? err.message : 'OAuth login failed.';
    }
  }

  onMount(async () => {
    readParams();
    try {
      providers = await listAuthProviders();
    } catch {
      providers = [];
    } finally {
      loadingProviders = false;
    }

    if (isLoggedIn()) {
      await approve();
      return;
    }

    status = 'auth_required';
  });
</script>

<div class="flex min-h-screen items-center justify-center px-4 py-10" data-testid="cli-login-page">
  <div class="grid w-full max-w-5xl gap-8 lg:grid-cols-[1.05fr_minmax(380px,460px)]">
    <div class="hidden flex-col justify-between rounded-[2rem] border border-white/50 bg-white/60 p-8 shadow-[0_20px_80px_rgba(15,23,42,0.08)] backdrop-blur lg:flex">
      <div class="space-y-6">
        <div class="bg-primary/10 text-primary flex size-12 items-center justify-center rounded-2xl">
          <Link2 class="size-6" />
        </div>
        <div class="space-y-3">
          <p class="text-sm font-medium uppercase tracking-[0.2em] text-sky-700">CLI Device Login</p>
          <h1 class="text-4xl font-semibold tracking-tight text-slate-950">Approve the terminal session in one browser step.</h1>
          <p class="max-w-xl text-sm leading-6 text-slate-600">
            This page links your current browser sign-in to the pending <code>pccli</code> device session. The CLI never needs your password directly.
          </p>
        </div>
      </div>

      <div class="grid gap-3 text-sm text-slate-600">
        <div class="rounded-2xl border border-slate-200/70 bg-white/80 p-4">
          Session ID: <span class="font-mono text-xs text-slate-900">{sessionId || 'N/A'}</span>
        </div>
        <div class="rounded-2xl border border-slate-200/70 bg-white/80 p-4">
          User Code: <span class="font-mono text-xs text-slate-900">{userCode || 'N/A'}</span>
        </div>
      </div>
    </div>

    <Card.Root class="border-white/60 bg-white/85 shadow-[0_20px_80px_rgba(15,23,42,0.12)] backdrop-blur">
      <Card.Header class="space-y-4">
        <div class="bg-primary/10 text-primary flex size-12 items-center justify-center rounded-2xl">
          {#if status === 'approved'}
            <CheckCircle2 class="size-5" />
          {:else}
            <KeyRound class="size-5" />
          {/if}
        </div>
        <div class="space-y-1">
          <Card.Title class="text-3xl tracking-tight" data-testid="cli-login-heading">Authorize CLI Login</Card.Title>
          <Card.Description>
            Sign in here, then approve the pending terminal session.
          </Card.Description>
        </div>
      </Card.Header>
      <Card.Content class="space-y-5">
        <div class="grid gap-3 rounded-2xl border border-slate-200/80 bg-slate-50/80 p-4 text-sm text-slate-600">
          <div>
            <span class="font-medium text-slate-900">Session ID:</span>
            <span class="ml-2 break-all font-mono text-xs">{sessionId || 'N/A'}</span>
          </div>
          <div>
            <span class="font-medium text-slate-900">User Code:</span>
            <span class="ml-2 font-mono text-xs">{userCode || 'N/A'}</span>
          </div>
        </div>

        {#if message}
          <Alert data-testid="cli-login-success">
            <AlertTitle>Approved</AlertTitle>
            <AlertDescription>{message}</AlertDescription>
          </Alert>
        {/if}

        {#if error}
          <Alert variant="destructive" data-testid="cli-login-error">
            <AlertTitle>Approval failed</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        {/if}

        {#if status === 'approved'}
          <Button class="w-full" data-testid="cli-login-close" onclick={() => window.close()}>
            Close Window
          </Button>
        {:else if loadingApprove || status === 'approving'}
          <div class="flex items-center gap-3 rounded-2xl border border-slate-200/80 bg-slate-50/80 px-4 py-3 text-sm text-slate-600" data-testid="cli-login-approving">
            <LoaderCircle class="size-4 animate-spin" />
            <span>Approving CLI login...</span>
          </div>
        {:else}
          <form class="space-y-5" onsubmit={handlePasswordLogin} data-testid="cli-login-form">
            <div class="space-y-2">
              <Label for="cli-login-email">Email</Label>
              <Input
                id="cli-login-email"
                type="email"
                bind:value={email}
                required
                autocomplete="email"
                data-testid="cli-login-email"
              />
            </div>

            <div class="space-y-2">
              <Label for="cli-login-password">Password</Label>
              <Input
                id="cli-login-password"
                type="password"
                bind:value={password}
                required
                autocomplete="current-password"
                data-testid="cli-login-password"
              />
            </div>

            <Button type="submit" class="w-full" disabled={loadingPassword} data-testid="cli-login-submit">
              {loadingPassword ? 'Signing in...' : 'Sign In and Approve'}
            </Button>
          </form>

          <div class="space-y-3 border-t border-slate-200/80 pt-4" data-testid="cli-login-oauth">
            <div class="text-sm font-medium text-slate-900">Or continue with OAuth</div>
            {#if loadingProviders}
              <div class="text-sm text-slate-500">Loading OAuth providers...</div>
            {:else if providers.length === 0}
              <div class="text-sm text-slate-500">No OAuth providers enabled.</div>
            {:else}
              <div class="grid gap-2">
                {#each providers as provider}
                  <Button
                    type="button"
                    variant="outline"
                    class="w-full"
                    data-testid={`cli-login-oauth-${provider.name}`}
                    onclick={() => handleOAuthLogin(provider.name)}
                  >
                    Continue with {provider.displayName}
                  </Button>
                {/each}
              </div>
            {/if}
          </div>
        {/if}
      </Card.Content>
    </Card.Root>
  </div>
</div>
