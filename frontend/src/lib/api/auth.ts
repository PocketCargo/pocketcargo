import { PB_URL, authFetch, clearStoredAuth, getToken, parseJsonSafe, pb } from './core';

export interface AuthProviderInfo {
  name: string;
  displayName: string;
}

let authInitialized = false;

export function initAuth() {
  authInitialized = true;
}

export function isAuthInitialized(): boolean {
  return authInitialized;
}

export async function login(email: string, password: string) {
  const identity = email.trim();
  const res = await fetch('/api/collections/users/auth-with-password', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ identity, password })
  });

  const payload = await res.json().catch(() => ({}));
  if (!res.ok) {
    const message = String(payload?.message || payload?.error || 'Login failed');
    throw new Error(message);
  }

  localStorage.setItem('auth_token', payload.token);
  localStorage.setItem('user_id', payload.record?.id || '');
  return payload;
}

export async function loginWithOAuth(provider: string) {
  const data = await pb.collection('users').authWithOAuth2({ provider });
  localStorage.setItem('auth_token', data.token);
  localStorage.setItem('user_id', data.record.id);
  return data;
}

export async function listAuthProviders(): Promise<AuthProviderInfo[]> {
  const methods = await pb.collection('users').listAuthMethods();
  if (!methods?.oauth2?.enabled) {
    return [];
  }
  return (methods.oauth2.providers || []).map((p: unknown) => {
    const provider = p as { name?: string; displayName?: string };
    return {
      name: provider.name || '',
      displayName: provider.displayName || provider.name || ''
    };
  }).filter((p) => p.name);
}

export function logout() {
  clearStoredAuth();
}

export function isLoggedIn(): boolean {
  return !!getToken();
}

export async function approveCliAuth(sessionId: string, userCode: string) {
  const token = getToken();
  if (!token) {
    throw new Error('Not authenticated');
  }

  const res = await authFetch(`${PB_URL}/api/pocketcargo/cli-auth/approve`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Authorization': `Bearer ${token}`
    },
    body: JSON.stringify({
      session_id: sessionId,
      user_code: userCode
    })
  });

  const payload = await parseJsonSafe(res);
  if (!res.ok) {
    const message = String((payload as any)?.message || (payload as any)?.error || 'Failed to approve CLI login');
    throw new Error(message);
  }
  return payload;
}
