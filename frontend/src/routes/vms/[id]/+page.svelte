<script lang="ts">
  import { onMount } from 'svelte';
  import { page } from '$app/stores';

  const vmId = $page.params.id || '';

  onMount(() => {
    if (!vmId) {
      window.location.href = '/vps';
      return;
    }
    window.location.href = `/vps/${vmId}`;
  });
</script>

<div class="flex min-h-screen items-center justify-center">
  <p class="text-sm text-muted-foreground">Redirecting to VPS detail...</p>
</div>
