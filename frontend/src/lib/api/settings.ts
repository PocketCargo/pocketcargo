import { PB_URL, authFetch, parseJsonSafe, requireToken } from './core';

export type SettingKind = 'string' | 'secret' | 'bool' | 'int' | 'select';
export type SettingSource = 'database' | 'environment' | 'default';

export interface SettingGroup {
  key: string;
  label: string;
  description: string;
}

export interface SettingField {
  key: string;
  group: string;
  label: string;
  description: string;
  kind: SettingKind;
  secret: boolean;
  value?: string;
  configured: boolean;
  source: SettingSource;
  options?: string[];
  placeholder?: string;
  default?: string;
}

export interface SettingsResponse {
  groups: SettingGroup[];
  items: SettingField[];
}

export interface SettingsUpdate {
  values?: Record<string, string>;
  clear?: string[];
}

async function settingsRequest(method = 'GET', input?: SettingsUpdate): Promise<SettingsResponse> {
  const response = await authFetch(`${PB_URL}/api/settings/config`, {
    method,
    headers: {
      Authorization: `Bearer ${requireToken()}`,
      ...(input ? { 'Content-Type': 'application/json' } : {})
    },
    body: input ? JSON.stringify(input) : undefined
  });
  const payload = await parseJsonSafe<SettingsResponse & { error?: string; message?: string }>(response);
  if (!response.ok) {
    throw new Error(payload.error || payload.message || 'Unable to access settings');
  }
  return payload;
}

export async function fetchSettingsConfig(): Promise<SettingsResponse> {
  return settingsRequest('GET');
}

export async function saveSettingsConfig(input: SettingsUpdate): Promise<SettingsResponse> {
  return settingsRequest('PUT', input);
}
