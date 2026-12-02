import { writable, derived, type Readable } from 'svelte/store';
import { fetchCapabilities, type CapabilitySnapshot } from '$lib/api/system';

type CapabilityStoreState = {
  loaded: boolean;
  edition: string;
  capabilities: Record<string, boolean>;
};

const initial: CapabilityStoreState = {
  loaded: false,
  edition: 'unknown',
  capabilities: {}
};

const internal = writable<CapabilityStoreState>(initial);

let loadOnce: Promise<void> | null = null;

// loadCapabilities fetches the live snapshot from the backend and
// populates the store. Subsequent calls return the cached promise so
// many components mounting at once all share one network round-trip.
// Pass force=true to re-fetch (e.g. after a superuser flips a capability
// through the admin endpoint and the UI wants to reflect it without a
// full reload).
export function loadCapabilities(force = false): Promise<void> {
  if (loadOnce && !force) return loadOnce;
  loadOnce = (async () => {
    const snap: CapabilitySnapshot = await fetchCapabilities();
    internal.set({
      loaded: true,
      edition: snap.edition,
      capabilities: snap.capabilities
    });
  })();
  return loadOnce;
}

// capabilities is a derived store keyed by name. Components consume it
// as `$capabilities.multi_host` etc.; unknown names default to false
// (fail-closed) so code that gates a feature on a future capability
// name still renders sensibly when read against an older backend.
export const capabilities: Readable<Record<string, boolean>> = derived(
  internal,
  ($s) => new Proxy($s.capabilities, {
    get(target, prop) {
      if (typeof prop !== 'string') return false;
      return Boolean(target[prop]);
    }
  }) as Record<string, boolean>
);

// edition surfaces the edition label the backend reports (e.g. "core",
// "pro"). UI can use it for cosmetic branding; gating logic should
// prefer the capability map.
export const edition: Readable<string> = derived(internal, ($s) => $s.edition);

// capabilitiesLoaded is true once the first fetch finishes. UI that
// wants to hide a feature *during* the very first load can use this to
// show a skeleton instead of flashing the default-off state.
export const capabilitiesLoaded: Readable<boolean> = derived(internal, ($s) => $s.loaded);
