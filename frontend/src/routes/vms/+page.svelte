<script lang="ts">
  import { onMount } from 'svelte';

  onMount(() => {
    window.location.href = '/vps';
  });
</script>

<div class="flex min-h-screen items-center justify-center">
  <p class="text-sm text-muted-foreground">Redirecting to VPS...</p>
</div>
