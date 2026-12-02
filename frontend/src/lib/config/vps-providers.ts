export interface VPSProviderOption {
  value: string;
  label: string;
}

export interface VPSProviderConfig extends VPSProviderOption {
  defaultRegion: string;
  defaultSize: string;
  regions: readonly VPSProviderOption[];
  sizes: readonly VPSProviderOption[];
}

// Curated presets for the VPS creation form. Values are sent to the provider API.
export const vpsProviderConfigs: readonly VPSProviderConfig[] = [
  {
    value: 'digitalocean',
    label: 'DigitalOcean',
    defaultRegion: 'sgp1',
    defaultSize: 's-1vcpu-1gb',
    regions: [
      { value: 'sfo3', label: 'US West — San Francisco' },
      { value: 'nyc3', label: 'US East — New York' },
      { value: 'sgp1', label: 'Singapore' },
      { value: 'fra1', label: 'Europe — Frankfurt, Germany' }
    ],
    sizes: [
      { value: 's-1vcpu-512mb-10gb', label: '512 MB RAM · 1 vCPU' },
      { value: 's-1vcpu-1gb', label: '1 GB RAM · 1 vCPU' },
      { value: 's-1vcpu-2gb', label: '2 GB RAM · 1 vCPU' }
    ]
  }
];

export const defaultVPSProvider = vpsProviderConfigs[0];
