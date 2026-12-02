<script lang="ts">
  import { onMount } from 'svelte';

  onMount(() => {
    const token = localStorage.getItem('auth_token');
    window.location.href = token ? '/vps' : '/login';
  });
</script>

<div class="flex min-h-screen items-center justify-center">
  <p class="text-sm text-muted-foreground">Redirecting...</p>
</div>
