import { PB_URL, authFetch, parseJsonSafe, requireToken } from './core';

export type TaskStatus = 'pending' | 'running' | 'succeeded' | 'failed';

export interface Task {
  id: string;
  type: string;
  status: TaskStatus;
  instance_id: string;
  group_id: string;
  host_id: string;
  retry_count: number;
  max_retries: number;
  error_message: string;
  scheduled_at: string | null;
  started_at: string | null;
  completed_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface TaskListFilter {
  status?: string;
  type?: string;
  instance_id?: string;
  group_id?: string;
  host_id?: string;
  limit?: number;
}

export async function fetchTasks(filter: TaskListFilter = {}): Promise<Task[]> {
  const token = requireToken();
  const query = new URLSearchParams();
  if (filter.status) query.set('status', filter.status);
  if (filter.type) query.set('type', filter.type);
  if (filter.instance_id) query.set('instance_id', filter.instance_id);
  if (filter.group_id) query.set('group_id', filter.group_id);
  if (filter.host_id) query.set('host_id', filter.host_id);
  query.set('limit', String(filter.limit || 200));
  const res = await authFetch(`${PB_URL}/api/tasks?${query.toString()}`, {
    headers: { Authorization: `Bearer ${token}` }
  });
  const payload = await parseJsonSafe<{ items?: Task[]; error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load tasks');
  }
  return payload.items || [];
}

export async function getTask(id: string): Promise<Task> {
  const token = requireToken();
  const res = await authFetch(`${PB_URL}/api/tasks/${encodeURIComponent(id)}`, {
    headers: { Authorization: `Bearer ${token}` }
  });
  const payload = await parseJsonSafe<Task & { error?: string; message?: string }>(res);
  if (!res.ok) {
    throw new Error(payload.error || payload.message || 'Failed to load task');
  }
  return payload;
}
