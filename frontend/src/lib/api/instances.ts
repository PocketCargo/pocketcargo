import { PB_URL, authFetch, parseJsonSafe, requireToken } from './core';

export type BackupMode = 'daily_full' | 'streaming';

export interface Instance {
  id: string;
  group_id: string;
  name: string;
  image: string;
  image_name: string;
  image_version: string;
  image_digest: string;
  release_prepared: boolean;
  current_version_id: string;
  backup_mode: BackupMode;
  cors_origins: string[];
  status: string;
  retention_state: string;
  host_port: number;
  container_id: string;
  domain: string;
  default_domain: string;
  domain_dns_managed: boolean;
  domain_cert_mode: string;
  domain_cert_mode_effective: string;
  domain_tls_configured: boolean;
  disk_limit_mb: number;
  backup_purge_after?: string | null;
  stopped_at?: string | null;
  last_error_message: string;
  current_spec_id: string;
  current_generation: string;
  created_at: string;
  updated_at: string;
}

export interface CreateInstanceWarning {
  code: string;
  message: string;
}

export interface CreateInstanceResponse extends Instance {
  warnings?: CreateInstanceWarning[];
}

export interface InstanceLifecycleResponse {
  ok: boolean;
  instance_id: string;
  status: string;
  state: string;
  task_id: string;
}

export type BackupRestoreType = 'daily_full' | 'manual' | 'final_on_stop';
export type RestoreSourceType = BackupRestoreType | 'streaming';

export function isRestorableBackupType(value: string): value is BackupRestoreType {
  return value === 'daily_full' || value === 'manual' || value === 'final_on_stop';
}

export interface InstanceRestoreResponse {
  ok: boolean;
  instance_id: string;
  status: string;
  state: string;
  task_id: string;
  source_type: RestoreSourceType;
  source_instance_id: string;
  backup_id: string;
  source_generation_id: string;
  restore_timestamp: string;
}

export interface InstanceLogsResponse {
  ok: boolean;
  instance_id: string;
  container_id: string;
  tail: number;
  since?: string;
  timestamps: boolean;
  logs: string;
}

export interface Artifact {
  id: string;
  kind: 'hook' | 'migration' | 'db';
  path: string;
  sha256: string;
  size: number;
  is_deleted: boolean;
}

export interface ArtifactUploadResponse {
  ok: boolean;
  instance_id: string;
  kind: string;
  path: string;
  artifact_id: string;
  version_id: string;
  version_no: number;
  draft_reused: boolean;
  path_replaced: boolean;
  sha256: string;
  size: number;
}

export interface InstanceEnvVariable {
  key: string;
  value: string;
  is_secret: boolean;
}

export interface InstanceVersionFile {
  artifact_id: string;
  kind: 'hook' | 'migration' | 'db';
  path: string;
  target_path: string;
  sha256: string;
  size: number;
}

export interface InstanceVersionView {
  image: string;
  image_name: string;
  image_version: string;
  image_digest: string;
  recovery_ready: boolean;
  id: string;
  version_no: number;
  status: string;
  files: InstanceVersionFile[];
  envs: InstanceEnvVariable[];
}

export interface DbGenerationSummary {
  id: string;
}

export interface InstanceVersionFilesSummary {
  ok: boolean;
  instance_id: string;
  current_db_generation: DbGenerationSummary | null;
  current_version: InstanceVersionView | null;
  draft_version: InstanceVersionView | null;
}

export interface InstanceBackupSummary {
  id: string;
  instance_id: string;
  task_id: string;
  type: string;
  status: string;
  db_generation: string;
  storage_snapshot_id: string;
  storage_path: string;
  file_size: number;
  error_message: string;
  meta?: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface InstanceDbGenerationSummary {
  id: string;
  instance_id: string;
  generation_no: number;
  status: string;
  source: string;
  base_backup_id: string;
  source_generation_id: string;
  storage_snapshot_id: string;
  storage_provider: string;
  bucket: string;
  object_prefix: string;
  restore_timestamp: string;
  notes: string;
  created_at: string;
  updated_at: string;
}

export interface InstanceStorageSnapshotSummary {
  id: string;
  instance_id: string;
  snapshot_no: number;
  status: string;
  source: string;
  backup_id: string;
  storage_provider: string;
  bucket: string;
  object_prefix: string;
  watermark_ts: string;
  source_snapshot_id: string;
  notes: string;
  meta?: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

function authHeader(token: string): Record<string, string> {
  return { Authorization: `Bearer ${token}` };
}

function parseCorsOrigins(raw: unknown): string[] {
  if (Array.isArray(raw)) {
    return raw
      .map((item) => String(item ?? '').trim())
      .filter((item) => item.length > 0);
  }
  const text = String(raw ?? '').trim();
  if (!text) return [];
  return text
    .split(/[\n,]/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

function normalizeCorsOriginsInput(raw: string | string[] | undefined): string {
  if (raw === undefined) {
    return '';
  }
  if (Array.isArray(raw)) {
    return raw
      .map((item) => String(item ?? '').trim())
      .filter((item) => item.length > 0)
      .join(', ');
  }
  return String(raw).trim();
}

function normalizeInstance(raw: unknown): Instance {
  const item = (raw || {}) as Record<string, unknown>;
  return {
    id: String(item.id || ''),
    group_id: String(item.group_id || ''),
    name: String(item.name || ''),
    image: String(item.image || ''),
    image_name: String(item.image_name || ''),
    image_version: String(item.image_version || ''),
    image_digest: String(item.image_digest || ''),
    release_prepared: item.release_prepared !== false,
    current_version_id: String(item.current_version_id || ''),
    backup_mode: (String(item.backup_mode || 'daily_full') === 'streaming' ? 'streaming' : 'daily_full'),
    cors_origins: parseCorsOrigins(item.cors_origins),
    status: String(item.status || ''),
    retention_state: String(item.retention_state || ''),
    host_port: Number(item.host_port || 0),
    container_id: String(item.container_id || ''),
    domain: String(item.domain || ''),
    default_domain: String(item.default_domain || ''),
    domain_dns_managed: Boolean(item.domain_dns_managed),
    domain_cert_mode: String(item.domain_cert_mode || ''),
    domain_cert_mode_effective: String(item.domain_cert_mode_effective || ''),
    domain_tls_configured: Boolean(item.domain_tls_configured),
    disk_limit_mb: Number(item.disk_limit_mb || 0),
    backup_purge_after: item.backup_purge_after ? String(item.backup_purge_after) : null,
    stopped_at: item.stopped_at ? String(item.stopped_at) : null,
    last_error_message: String(item.last_error_message || ''),
    current_spec_id: String(item.current_spec_id || ''),
    current_generation: String(item.current_generation || ''),
    created_at: String(item.created_at || ''),
    updated_at: String(item.updated_at || '')
  };
}

export async function fetchInstances(options: { groupId?: string; limit?: number; includeDeleted?: boolean } = {}): Promise<Instance[]> {
  const token = requireToken();
  const q = new URLSearchParams();
  if (options.groupId) q.set('group_id', options.groupId);
  if (options.limit && options.limit > 0) q.set('limit', String(options.limit));
  if (options.includeDeleted) q.set('include_deleted', '1');
  const query = q.toString();
  const url = `${PB_URL}/api/instances${query ? `?${query}` : ''}`;
  const res = await authFetch(url, { headers: authHeader(token) });
  const payload = await parseJsonSafe<{ items?: unknown[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load instances');
  }
  return (payload.items || []).map(normalizeInstance);
}

export async function getInstance(id: string): Promise<Instance | null> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(id)}`, {
    headers: authHeader(token)
  });
  if (res.status === 404) {
    return null;
  }
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    const message = String(payload.error || payload.message || 'Failed to load instance');
    throw new Error(message);
  }
  return normalizeInstance(payload);
}

export async function createInstance(input: {
  group_id: string;
  name: string;
  image_id?: string;
  domain?: string;
  backup_mode?: BackupMode;
  cors_origins?: string | string[];
  host_port?: number;
  disk_limit_mb?: number;
}): Promise<CreateInstanceResponse> {
  const token = requireToken();
  const body: Record<string, unknown> = {
    group_id: input.group_id,
    name: input.name.trim().toLowerCase(),
    image_id: input.image_id || '',
    domain: (input.domain || '').trim().toLowerCase(),
    backup_mode: input.backup_mode || 'daily_full',
    cors_origins: normalizeCorsOriginsInput(input.cors_origins)
  };
  if ((input.host_port || 0) > 0) {
    body.host_port = input.host_port;
  }
  if ((input.disk_limit_mb || 0) > 0) {
    body.disk_limit_mb = input.disk_limit_mb;
  }
  const res = await authFetch(`${PB_URL}/api/instances`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(body)
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    const message = String(payload.error || payload.message || 'Failed to create instance');
    throw new Error(message);
  }

  const result = normalizeInstance(payload);
  const warningsRaw = payload.warnings;
  const warnings: CreateInstanceWarning[] = Array.isArray(warningsRaw)
    ? warningsRaw.map((item) => {
        const row = (item || {}) as Record<string, unknown>;
        return {
          code: String(row.code || ''),
          message: String(row.message || '')
        };
      })
    : [];

  return { ...result, warnings };
}

export async function updateInstance(
  id: string,
  patch: {
    group_id?: string;
    name?: string;
    backup_mode?: BackupMode;
    cors_origins?: string | string[];
    host_port?: number;
    domain?: string;
    domain_cert_mode?: string;
    domain_tls_cert?: string;
    domain_tls_key?: string;
    disk_limit_mb?: number;
  }
): Promise<Instance> {
  const token = requireToken();
  const payload: Record<string, unknown> = {};
  if (patch.group_id !== undefined) payload.group_id = patch.group_id;
  if (patch.name !== undefined) payload.name = patch.name.trim().toLowerCase();
  if (patch.backup_mode !== undefined) payload.backup_mode = patch.backup_mode;
  if (patch.cors_origins !== undefined) payload.cors_origins = normalizeCorsOriginsInput(patch.cors_origins);
  if (patch.host_port !== undefined) payload.host_port = patch.host_port;
  if (patch.domain !== undefined) payload.domain = patch.domain.trim().toLowerCase();
  if (patch.domain_cert_mode !== undefined) payload.domain_cert_mode = patch.domain_cert_mode;
  if (patch.domain_tls_cert !== undefined) payload.domain_tls_cert = patch.domain_tls_cert;
  if (patch.domain_tls_key !== undefined) payload.domain_tls_key = patch.domain_tls_key;
  if (patch.disk_limit_mb !== undefined) payload.disk_limit_mb = patch.disk_limit_mb;

  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify(payload)
  });
  const body = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(body.error || body.message || 'Failed to update instance'));
  }
  return normalizeInstance(body);
}

async function postInstanceAction(
  id: string,
  action: string,
  body?: Record<string, unknown>
): Promise<InstanceLifecycleResponse> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(id)}/${action}`, {
    method: 'POST',
    headers: body
      ? {
          ...authHeader(token),
          'Content-Type': 'application/json'
        }
      : authHeader(token),
    body: body ? JSON.stringify(body) : undefined
  });
  const payload = await parseJsonSafe<InstanceLifecycleResponse & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || `Failed to ${action} instance`);
  }
  return payload;
}

export function startInstance(id: string) {
  return postInstanceAction(id, 'start');
}

export function restartInstance(id: string) {
  return postInstanceAction(id, 'restart');
}

export function stopInstance(id: string, options: { full_backup_on_stop?: boolean } = {}) {
  const body = options.full_backup_on_stop !== undefined
    ? { full_backup_on_stop: options.full_backup_on_stop }
    : undefined;
  return postInstanceAction(id, 'stop', body);
}

export function purgeInstance(id: string, force = false) {
  const token = requireToken();
  const suffix = force ? '?force=1' : '';
  return authFetch(`${PB_URL}/api/instances/${encodeURIComponent(id)}/purge${suffix}`, {
    method: 'POST',
    headers: authHeader(token)
  }).then(async (res) => {
    const payload = await parseJsonSafe<InstanceLifecycleResponse & { error?: string; message?: string }>(res);
    if (!res.ok) {
      throw new Error(payload.error || payload.message || 'Failed to purge instance');
    }
    return payload;
  });
}

export async function deleteInstance(id: string): Promise<InstanceLifecycleResponse> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<InstanceLifecycleResponse & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to delete instance');
  }
  return payload;
}

export async function restoreInstance(
  id: string,
  input: {
    source_type: RestoreSourceType;
    source_instance_id?: string;
    backup_id?: string;
    source_generation_id?: string;
    restore_timestamp?: string;
  }
): Promise<InstanceRestoreResponse> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(id)}/restore`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({
      source_type: input.source_type,
      source_instance_id: String(input.source_instance_id || '').trim(),
      backup_id: String(input.backup_id || '').trim(),
      source_generation_id: String(input.source_generation_id || '').trim(),
      restore_timestamp: String(input.restore_timestamp || '').trim()
    })
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to queue restore'));
  }
  const rawSourceType = String(payload.source_type || 'daily_full');
  return {
    ok: Boolean(payload.ok),
    instance_id: String(payload.instance_id || ''),
    status: String(payload.status || ''),
    state: String(payload.state || ''),
    task_id: String(payload.task_id || ''),
    source_type: rawSourceType === 'streaming' || isRestorableBackupType(rawSourceType) ? rawSourceType : 'daily_full',
    source_instance_id: String(payload.source_instance_id || ''),
    backup_id: String(payload.backup_id || ''),
    source_generation_id: String(payload.source_generation_id || ''),
    restore_timestamp: String(payload.restore_timestamp || '')
  };
}

export async function setInstanceBackupMode(instanceId: string, backupMode: BackupMode) {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/backup-mode`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ backup_mode: backupMode })
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to set backup mode'));
  }
  return payload as {
    ok: boolean;
    instance_id: string;
    backup_mode: BackupMode;
    previous_backup_mode: BackupMode;
    changed: boolean;
  };
}

export async function updateInstanceCorsOrigins(instanceId: string, corsOrigins: string[] | string) {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/cors`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ cors_origins: corsOrigins })
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to update CORS origins'));
  }
  return {
    ok: Boolean(payload.ok),
    instance_id: String(payload.instance_id || ''),
    cors_origins: parseCorsOrigins(payload.cors_origins),
    applies_on_next_restart: Boolean(payload.applies_on_next_restart)
  };
}

export async function getInstanceLogs(
  instanceId: string,
  options: { tail?: number; since?: string; timestamps?: boolean } = {}
): Promise<InstanceLogsResponse> {
  const token = requireToken();
  const q = new URLSearchParams();
  if (options.tail && options.tail > 0) q.set('tail', String(options.tail));
  if (options.since) q.set('since', options.since);
  if (options.timestamps) q.set('timestamps', '1');
  const url = `${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/logs${q.toString() ? `?${q.toString()}` : ''}`;

  const res = await authFetch(url, { headers: authHeader(token) });
  const payload = await parseJsonSafe<InstanceLogsResponse & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load logs');
  }
  return payload;
}

export async function listInstanceBackups(
  instanceId: string,
  filters: { type?: string; status?: string; limit?: number } = {}
): Promise<InstanceBackupSummary[]> {
  const token = requireToken();
  const q = new URLSearchParams({ instance_id: instanceId });
  if (filters.type) q.set('type', filters.type);
  if (filters.status) q.set('status', filters.status);
  if (filters.limit) q.set('limit', String(filters.limit));

  const res = await authFetch(`${PB_URL}/api/instance-backups?${q.toString()}`, {
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<{ items?: InstanceBackupSummary[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load backups');
  }
  return (payload.items || []).map((item) => ({
    id: String(item.id || ''),
    instance_id: String(item.instance_id || ''),
    task_id: String(item.task_id || ''),
    type: String(item.type || ''),
    status: String(item.status || ''),
    db_generation: String(item.db_generation || ''),
    storage_snapshot_id: String(item.storage_snapshot_id || ''),
    storage_path: String(item.storage_path || ''),
    file_size: Number(item.file_size || 0),
    error_message: String(item.error_message || ''),
    meta: item.meta && typeof item.meta === 'object' ? (item.meta as Record<string, unknown>) : undefined,
    created_at: String(item.created_at || ''),
    updated_at: String(item.updated_at || '')
  }));
}

export async function listInstanceDbGenerations(
  instanceId: string,
  filters: { limit?: number } = {}
): Promise<InstanceDbGenerationSummary[]> {
  const token = requireToken();
  const q = new URLSearchParams();
  if (filters.limit) q.set('limit', String(filters.limit));

  const res = await authFetch(
    `${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/db-generations${q.toString() ? `?${q.toString()}` : ''}`,
    { headers: authHeader(token) }
  );
  const payload = await parseJsonSafe<{ items?: Record<string, unknown>[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load DB generations');
  }
  return (payload.items || []).map((item) => ({
    id: String(item.id || ''),
    instance_id: String(item.instance_id || ''),
    generation_no: Number(item.generation_no || 0),
    status: String(item.status || ''),
    source: String(item.source || ''),
    base_backup_id: String(item.base_backup_id || ''),
    source_generation_id: String(item.source_generation_id || ''),
    storage_snapshot_id: String(item.storage_snapshot_id || ''),
    storage_provider: String(item.storage_provider || ''),
    bucket: String(item.bucket || ''),
    object_prefix: String(item.object_prefix || ''),
    restore_timestamp: String(item.restore_timestamp || ''),
    notes: String(item.notes || ''),
    created_at: String(item.created_at || ''),
    updated_at: String(item.updated_at || '')
  }));
}

export async function listInstanceStorageSnapshots(
  instanceId: string,
  filters: { limit?: number } = {}
): Promise<InstanceStorageSnapshotSummary[]> {
  const token = requireToken();
  const q = new URLSearchParams();
  if (filters.limit) q.set('limit', String(filters.limit));

  const res = await authFetch(
    `${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/storage-snapshots${q.toString() ? `?${q.toString()}` : ''}`,
    { headers: authHeader(token) }
  );
  const payload = await parseJsonSafe<{ items?: Record<string, unknown>[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load storage snapshots');
  }
  return (payload.items || []).map((item) => ({
    id: String(item.id || ''),
    instance_id: String(item.instance_id || ''),
    snapshot_no: Number(item.snapshot_no || 0),
    status: String(item.status || ''),
    source: String(item.source || ''),
    backup_id: String(item.backup_id || ''),
    storage_provider: String(item.storage_provider || ''),
    bucket: String(item.bucket || ''),
    object_prefix: String(item.object_prefix || ''),
    watermark_ts: String(item.watermark_ts || ''),
    source_snapshot_id: String(item.source_snapshot_id || ''),
    notes: String(item.notes || ''),
    meta: item.meta && typeof item.meta === 'object' ? (item.meta as Record<string, unknown>) : undefined,
    created_at: String(item.created_at || ''),
    updated_at: String(item.updated_at || '')
  }));
}

export async function createManualBackup(instanceId: string): Promise<{ ok: boolean; instance_id: string; task_id: string; state: string }> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instance-backups`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ instance_id: instanceId })
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to create backup'));
  }
  return {
    ok: Boolean(payload.ok),
    instance_id: String(payload.instance_id || ''),
    task_id: String(payload.task_id || ''),
    state: String(payload.state || '')
  };
}

export async function uploadInstanceArtifact(
  instanceId: string,
  data: { kind: 'hook' | 'migration' | 'db'; path?: string; file: File }
): Promise<ArtifactUploadResponse> {
  const token = requireToken();
  const form = new FormData();
  form.append('kind', data.kind);
  if (data.path) {
    form.append('path', data.path.trim());
  }
  form.append('file', data.file);

  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/artifacts`, {
    method: 'POST',
    headers: authHeader(token),
    body: form
  });
  const payload = await parseJsonSafe<ArtifactUploadResponse & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to upload artifact');
  }
  return payload;
}

export async function listInstanceArtifacts(
  instanceId: string,
  options: { kind?: string; limit?: number } = {}
): Promise<Artifact[]> {
  const token = requireToken();
  const q = new URLSearchParams();
  if (options.kind) q.set('kind', options.kind);
  if (options.limit) q.set('limit', String(options.limit));

  const res = await authFetch(
    `${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/artifacts${q.toString() ? `?${q.toString()}` : ''}`,
    { headers: authHeader(token) }
  );
  const payload = await parseJsonSafe<{ items?: Artifact[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load artifacts');
  }
  return payload.items || [];
}

export async function deleteArtifactPath(
  instanceId: string,
  kind: 'hook' | 'migration' | 'db',
  path: string
): Promise<{ ok: boolean; removed: boolean }> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/artifacts/delete`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ kind, path })
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to delete artifact path'));
  }
  return {
    ok: Boolean(payload.ok),
    removed: Boolean(payload.removed)
  };
}

export async function listInstanceEnvs(instanceId: string): Promise<InstanceEnvVariable[]> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/envs`, {
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<{ items?: InstanceEnvVariable[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load env vars');
  }
  return payload.items || [];
}

export async function upsertInstanceEnvs(
  instanceId: string,
  items: Array<{ key: string; value: string; is_secret?: boolean }>
): Promise<{ ok: boolean; version_id: string; version_no: number; items: InstanceEnvVariable[] }> {
  const token = requireToken();
  const payloadItems = items.map((item) => ({
    key: String(item.key || '').trim(),
    value: String(item.value ?? ''),
    is_secret: !!item.is_secret
  }));

  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/envs/upsert`, {
    method: 'POST',
    headers: {
      ...authHeader(token),
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ items: payloadItems })
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to update env vars'));
  }
  return {
    ok: Boolean(payload.ok),
    version_id: String(payload.version_id || ''),
    version_no: Number(payload.version_no || 0),
    items: Array.isArray(payload.items) ? (payload.items as InstanceEnvVariable[]) : []
  };
}

export async function deleteInstanceEnv(instanceId: string, key: string): Promise<{ ok: boolean; removed: boolean }> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/envs/${encodeURIComponent(key)}`, {
    method: 'DELETE',
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to delete env var'));
  }
  return {
    ok: Boolean(payload.ok),
    removed: Boolean(payload.removed)
  };
}

export async function getInstanceVersionFiles(instanceId: string): Promise<InstanceVersionFilesSummary> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/version-files`, {
    headers: authHeader(token)
  });
  const payload = await parseJsonSafe<InstanceVersionFilesSummary & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load version files');
  }
  return payload;
}

export async function submitInstanceVersion(
  instanceId: string,
  versionId: string
): Promise<{ ok: boolean; instance_id: string; version_id: string; version_no: number; status: string }> {
  const token = requireToken();
  const res = await authFetch(
    `${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/versions/${encodeURIComponent(versionId)}/submit`,
    {
      method: 'POST',
      headers: authHeader(token)
    }
  );
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to submit version'));
  }
  return {
    ok: Boolean(payload.ok),
    instance_id: String(payload.instance_id || ''),
    version_id: String(payload.version_id || ''),
    version_no: Number(payload.version_no || 0),
    status: String(payload.status || '')
  };
}

export async function publishInstanceVersion(
  instanceId: string,
  versionId: string
): Promise<{
  ok: boolean;
  instance_id: string;
  version_id: string;
  version_no: number;
  status: string;
  task_id?: string;
  runtime_action?: string;
  warning?: string;
}> {
  const token = requireToken();
  const res = await authFetch(
    `${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/versions/${encodeURIComponent(versionId)}/publish`,
    {
      method: 'POST',
      headers: authHeader(token)
    }
  );
  const payload = await parseJsonSafe<Record<string, unknown>>(res);
  if (!res.ok) {
    throw new Error(String(payload.error || payload.message || 'Failed to publish version'));
  }
  return {
    ok: Boolean(payload.ok),
    instance_id: String(payload.instance_id || ''),
    version_id: String(payload.version_id || ''),
    version_no: Number(payload.version_no || 0),
    status: String(payload.status || ''),
    task_id: payload.task_id ? String(payload.task_id) : undefined,
    runtime_action: payload.runtime_action ? String(payload.runtime_action) : undefined,
    warning: payload.warning ? String(payload.warning) : undefined
  };
}

export interface InstanceRelease {
  id: string;
  version_no: number;
  status: string;
  image: string;
  image_name: string;
  image_version: string;
  image_digest: string;
  recovery_ready: boolean;
}

export async function stageInstanceImage(instanceId: string, imageId: string): Promise<InstanceVersionView> {
  const response = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/versions/draft/image`, {
    method: 'PUT',
    headers: { Authorization: `Bearer ${requireToken()}`, 'Content-Type': 'application/json' },
    body: JSON.stringify(imageId === '__current' ? { use_current: true } : { image_id: imageId })
  });
  const payload = await parseJsonSafe(response);
  if (!response.ok) throw new Error(payload.error || 'Unable to update draft image');
  return payload;
}

export async function listInstanceReleases(instanceId: string): Promise<InstanceRelease[]> {
  const response = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/versions`, { headers: { Authorization: `Bearer ${requireToken()}` } });
  const payload = await parseJsonSafe(response);
  if (!response.ok) throw new Error(payload.error || 'Unable to load releases');
  return payload.items || [];
}

export async function rollbackInstanceRelease(instanceId: string, releaseId: string): Promise<void> {
  const response = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/versions/${encodeURIComponent(releaseId)}/rollback`, { method: 'POST', headers: { Authorization: `Bearer ${requireToken()}` } });
  const payload = await parseJsonSafe(response);
  if (!response.ok) throw new Error(payload.error || 'Unable to queue release rollback');
}

export async function retryInstanceRelease(instanceId: string, releaseId: string): Promise<void> {
  const response = await authFetch(`${PB_URL}/api/instances/${encodeURIComponent(instanceId)}/versions/${encodeURIComponent(releaseId)}/deploy`, { method: 'POST', headers: { Authorization: `Bearer ${requireToken()}` } });
  const payload = await parseJsonSafe(response);
  if (!response.ok) throw new Error(payload.error || 'Unable to queue release preparation');
}
