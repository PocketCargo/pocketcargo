import { PB_URL, parseJsonSafe } from './core';

export type CapabilitySnapshot = {
  edition: string;
  capabilities: Record<string, boolean>;
};

// fetchCapabilities reads /api/system/capabilities — the public endpoint
// every appkit binary exposes. The snapshot tells the UI which optional
// features (multi_host, provider_host_create, multi_user, ...) are
// currently enabled in this build, so we can show or hide the matching
// controls without a build-time edition flag.
export async function fetchCapabilities(): Promise<CapabilitySnapshot> {
  const res = await fetch(`${PB_URL}/api/system/capabilities`);
  if (!res.ok) {
    // Treat a missing or failing endpoint as "core-edition defaults":
    // every optional feature off. Keeps the UI working against older
    // backends and lets ssr/static prerenders proceed.
    return { edition: 'unknown', capabilities: {} };
  }
  const body = await parseJsonSafe<CapabilitySnapshot>(res);
  return {
    edition: String(body.edition || 'unknown'),
    capabilities: body.capabilities || {}
  };
}
