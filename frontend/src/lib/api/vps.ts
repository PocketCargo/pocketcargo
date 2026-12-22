import { PB_URL, authFetch, parseJsonSafe, requireToken } from './core';

export type AccessMode = 'ssh' | 'local';

export interface VPS {
  setup_mode: string;
  runtime_kind: string;
  runtime_owner?: string;
  runtime_tools_image?: string;
  vps_id: string;
  group_id: string;
  host_id: string;
  name: string;
  access_mode: AccessMode;
  host_status: string;
  group_status: string;
  provider: string;
  provider_host_id: string;
  region: string;
  provider_size: string;
  error_message: string;
  ip: string;
  instance_count: number;
  created_at: string;
  updated_at: string;
}

export interface CreateVPSInput {
  name: string;
  access_mode: AccessMode;
  // Provider-managed fields. The backend currently supports DigitalOcean.
  provider: string;
  region?: string;
  provider_size?: string;
}

export interface CreateVPSResponse {
  ok: boolean;
  vps_id: string;
  group_id: string;
  host_id: string;
  status: string;
  task_id: string;
  access_mode: AccessMode;
  provisioner: string;
}

export interface VPSCredentials {
  ok: boolean;
  vps_id: string;
  group_id: string;
  host_id: string;
  access_mode: AccessMode;
  ip: string;
  ssh_user: string;
  ssh_port: number;
  ssh_private_key: string;
  ssh_public_key: string;
  ssh_password: string;
  ssh_password_exists: boolean;
}

export interface DeleteVPSResponse {
  ok: boolean;
  vps_id: string;
  status: string;
  state: string;
  task_id: string;
  queued_stop_instance_count: number;
  queued_destroy_instance_count: number;
  waiting_instance_tasks: number;
  live_instance_count: number;
}

function authHeader(token: string): Record<string, string> {
  return { Authorization: `Bearer ${token}` };
}

export async function fetchVPS(limit = 100): Promise<VPS[]> {
  const token = requireToken();
  const query = new URLSearchParams({ limit: String(limit) });
  const res = await authFetch(`${PB_URL}/api/vps?${query.toString()}`, {
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<{ items?: VPS[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load VPS list');
  }
  return payload.items || [];
}

export async function getVPS(id: string): Promise<VPS> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/vps/${encodeURIComponent(id)}`, {
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<VPS & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load VPS');
  }
  return payload;
}

export async function getVPSCredentials(id: string): Promise<VPSCredentials> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/vps/${encodeURIComponent(id)}/credentials`, {
    headers: { Authorization: `Bearer ${token}`, 'Cache-Control': 'no-store' }
  });
  const payload = await parseJsonSafe<VPSCredentials & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load VPS credentials');
  }
  return payload;
}

export async function createVPS(input: CreateVPSInput): Promise<CreateVPSResponse> {
  const token = requireToken();
  const provider = (input.provider || '').trim();
  const body = {
    name: input.name.trim(),
    access_mode: input.access_mode,
    provider,
    region: (input.region || '').trim(),
    provider_size: (input.provider_size || '').trim()
  };
  const url = `${PB_URL}/api/vps`;

  const res = await authFetch(url, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(body)
  });
  const payload = await parseJsonSafe<CreateVPSResponse & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to create VPS');
  }
  return payload;
}

export async function deleteVPS(id: string): Promise<DeleteVPSResponse> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/vps/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<DeleteVPSResponse & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to delete VPS');
  }
  return payload;
}

export interface HostDoctorReport {
  runtime_available: boolean;
  ssh_host_key_fingerprint?: string;
  profile?: { owner_user: string; owner_uid: number; tools_image?: string };
  checks: { name: string; ok: boolean; detail: string }[];
}

export interface AttachHostInput {
  name: string;
  access_mode: AccessMode;
  ip?: string;
  ssh_user?: string;
  ssh_port?: number;
  ssh_key?: string;
  ssh_host_key_fingerprint?: string;
  tools_image?: string;
}

export interface BootstrapHostInput {
  name: string;
  ip?: string;
  ssh_user: string;
  ssh_port: number;
  ssh_key?: string;
  password?: string;
  ssh_host_key_fingerprint?: string;
  rotate_credentials?: boolean;
  local?: boolean;
}

async function attachRequest<T>(path: string, input: unknown): Promise<T> {
  const token = requireToken();
  const response = await authFetch(`${PB_URL}${path}`, {
    method: 'POST',
    headers: { ...authHeader(token), 'Content-Type': 'application/json' },
    body: JSON.stringify(input)
  });
  const payload = await parseJsonSafe<T & { error?: string }>(response);
  if (!response.ok) throw new Error(payload.error || 'Host attachment failed');
  return payload;
}

export function probeAttachedHost(input: AttachHostInput): Promise<HostDoctorReport> {
  return attachRequest('/api/vps/attach/doctor', input);
}
export function attachVPS(input: AttachHostInput): Promise<CreateVPSResponse> {
  return attachRequest('/api/vps/attach', input);
}
export function bootstrapVPS(input: BootstrapHostInput): Promise<CreateVPSResponse> {
  return attachRequest('/api/vps/bootstrap', {
    ...input,
    ip: input.local ? '' : (input.ip || '').trim(),
    ssh_port: input.ssh_port || 22
  });
}
export function retryHostAttachment(id: string, toolsImage = ''): Promise<{ task_id: string }> {
  return attachRequest(`/api/vps/${encodeURIComponent(id)}/retry-attach`, { tools_image: toolsImage.trim() });
}
export interface SyncVPSAgentResponse {
  ok: boolean;
  vps_id: string;
  group_id: string;
  host_id: string;
  status: string;
}

export async function syncVPSAgent(id: string): Promise<SyncVPSAgentResponse> {
  const token = requireToken();
  const response = await authFetch(`${PB_URL}/api/vps/${encodeURIComponent(id)}/sync-agent`, {
    method: 'POST',
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<SyncVPSAgentResponse & { error?: string; message?: string }>(response);
  if (!response.ok) {
    throw new Error(payload.error || payload.message || 'Failed to sync backup agent');
  }
  return payload;
}

export interface UpgradeVPSAgentResponse {
  ok: boolean;
  vps_id: string;
  group_id: string;
  host_id: string;
  task_id: string;
  status: string;
  release: string;
  target_tools_image: string;
}

export async function upgradeVPSAgent(id: string, release = ''): Promise<UpgradeVPSAgentResponse> {
  const token = requireToken();
  const trimmedRelease = release.trim();
  const response = await authFetch(`${PB_URL}/api/vps/${encodeURIComponent(id)}/upgrade-agent`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(trimmedRelease ? { release: trimmedRelease } : {})
  });
  const payload = await parseJsonSafe<UpgradeVPSAgentResponse & { error?: string; message?: string }>(response);
  if (!response.ok) {
    throw new Error(payload.error || payload.message || 'Failed to upgrade backup agent');
  }
  return payload;
}
