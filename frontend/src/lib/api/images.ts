import { PB_URL, authFetch, parseJsonSafe, requireToken } from './core';

export interface CustomImage {
  id: string;
  name: string;
  version: string;
  image: string;
}

export interface ImageCatalog {
  items: CustomImage[];
  default_image: string;
}

async function imageRequest(path: string, method = 'GET', input?: Omit<CustomImage, 'id'>) {
  const response = await authFetch(`${PB_URL}/api/settings/images${path}`, {
    method,
    headers: {
      Authorization: `Bearer ${requireToken()}`,
      ...(input ? { 'Content-Type': 'application/json' } : {})
    },
    body: input ? JSON.stringify(input) : undefined
  });
  if (response.status === 204) return;
  const payload = await parseJsonSafe(response);
  if (!response.ok) {
    throw new Error(payload.error || payload.message || 'Unable to load image settings');
  }
  return payload;
}

export async function fetchImageCatalog(): Promise<ImageCatalog> {
  return imageRequest('');
}

export async function saveCustomImage(input: Omit<CustomImage, 'id'>, id = ''): Promise<CustomImage> {
  return imageRequest(id ? `/${encodeURIComponent(id)}` : '', id ? 'PUT' : 'POST', input);
}

export async function deleteCustomImage(id: string): Promise<void> {
  await imageRequest(`/${encodeURIComponent(id)}`, 'DELETE');
}
