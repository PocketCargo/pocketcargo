import PocketBase from 'pocketbase';

// In dev, force same-origin so Vite proxy handles backend requests (avoids CORS).
// Production archives read the backend address from the editable pc-config.js.
declare global {
  interface Window { POCKETCARGO_CONFIG?: { apiBaseURL?: string } }
}
const runtimeURL = typeof window === 'undefined' ? undefined : window.POCKETCARGO_CONFIG?.apiBaseURL;
const PB_URL_RAW = runtimeURL ?? (import.meta.env.VITE_PB_URL as string | undefined);
export const PB_URL = (import.meta.env.DEV ? '' : (PB_URL_RAW ?? '')).trim().replace(/\/+$/, '');

// PocketBase SDK treats non-absolute base URLs as path-relative.
// Use '/' (root) when PB_URL is empty so requests resolve to '/api/...'.
const PB_SDK_URL = PB_URL || '/';

// PocketBase SDK instance
export const pb = new PocketBase(PB_SDK_URL);

export class UnauthorizedError extends Error {
  constructor(message = 'Unauthorized') {
    super(message);
    this.name = 'UnauthorizedError';
  }
}

// Get token from localStorage directly
export function getToken(): string | null {
  if (typeof localStorage === 'undefined') return null;
  return localStorage.getItem('auth_token');
}

export function getUserId(): string | null {
  if (typeof localStorage === 'undefined') return null;
  return localStorage.getItem('user_id');
}

export function requireToken(): string {
  const token = getToken();
  if (!token) {
    handleUnauthorized();
  }
  return token;
}

export function requireUserId(): string {
  const userId = getUserId();
  if (!userId) {
    handleUnauthorized();
  }
  return userId;
}

export function clearStoredAuth(): void {
  if (typeof localStorage === 'undefined') return;
  localStorage.removeItem('auth_token');
  localStorage.removeItem('user_id');
}

export function handleUnauthorized(): never {
  clearStoredAuth();
  if (typeof window !== 'undefined') {
    window.location.href = '/login';
  }
  throw new UnauthorizedError();
}

export async function authFetch(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const response = await fetch(input, init);
  if (response.status === 401) {
    handleUnauthorized();
  }
  return response;
}

export async function parseJsonSafe<T = any>(response: Response): Promise<T> {
  return response.json().catch(() => ({} as T));
}
