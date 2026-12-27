import type { Tracks } from './files'
import { request, qs } from './client'
import type { FileEntry } from './files'
import type { ViewerPlugin } from './plugins'
import type { AnonymousUploadInfo } from './anonymous'

export interface Share {
  id: string; ownerId: string; path: string; isDir: boolean; hasPassword: boolean
  expireAt?: string; maxDownloads: number; downloads: number; createdAt: string
}
export interface ShareMeta {
  id: string; name: string; isDir: boolean; size?: number; mime?: string; owner: string
  expireAt?: string; hasPassword: boolean; unlocked: boolean; downloadsLeft: number
  // Online preview is offered only for shares without a download limit.
  preview: boolean; viewers?: ViewerPlugin[]
  // Only the anonymous drive accepts uploads.
  upload?: AnonymousUploadInfo
}
export interface AppPassword { id: string; name: string; createdAt: string; lastUsedAt?: string }

// The anonymous drive answers the same visitor API under its own address.
export const ANONYMOUS_ID = '@anonymous'
const base = (id: string) => (id === ANONYMOUS_ID ? '/api/anonymous' : `/api/s/${id}`)

export const shareApi = {
  create: (s: { path: string; password: string; expireDays: number; maxDownloads: number }) => request<Share & { url: string }>('POST', '/api/shares', s),
  mine: () => request<{ items: Share[] }>('GET', '/api/shares'),
  all: () => request<{ items: Share[] }>('GET', '/api/admin/shares'),
  remove: (id: string) => request<void>('DELETE', `/api/shares/${id}`),
  // Public visitor API
  meta: (id: string) => request<ShareMeta>('GET', `${base(id)}/`),
  unlock: (id: string, password: string) => request<{ token: string }>('POST', `${base(id)}/unlock`, { password }),
  list: (id: string, path: string) => request<{ path: string; entries: FileEntry[] }>('GET', `${base(id)}/list?${qs({ path })}`),
  downloadUrl: (id: string, path: string, token?: string) => `${base(id)}/download?${qs(token ? { path, token } : { path })}`,
  zipUrl: (id: string, path: string, token?: string) => `${base(id)}/zip?${qs(token ? { path, token } : { path })}`,
  previewUrl: (id: string, path: string, token?: string) => `${base(id)}/download?${qs(token ? { path, token, inline: '1' } : { path, inline: '1' })}`,
  tracks: (id: string, path: string, token?: string) => request<Tracks>('GET', `${base(id)}/tracks?${qs(token ? { path, token } : { path })}`),
  subtitleUrl: (id: string, path: string, track: number, token?: string) =>
    `${base(id)}/subtitle?${qs(token ? { path, token, track: String(track) } : { path, track: String(track) })}`,
  previewToken: (id: string, path: string) => request<{ url: string; expiresIn: number }>('POST', `${base(id)}/token`, { path }),
  thumbUrl: (id: string, path: string, size = 256) => `${base(id)}/thumb?${qs({ path, size: String(size) })}`,
}

export const appPasswordApi = {
  list: () => request<{ items: AppPassword[] }>('GET', '/api/auth/app-passwords'),
  create: (name: string) => request<{ item: AppPassword; password: string }>('POST', '/api/auth/app-passwords', { name }),
  remove: (id: string) => request<void>('DELETE', `/api/auth/app-passwords/${id}`),
}
