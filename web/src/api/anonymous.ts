import { request } from './client'

/** 匿名网盘的管理员设置（管理接口，需要管理员登录）。 */
export interface AnonymousConfig { enabled: boolean; path: string; totalSize: number; maxFileSize: number; retentionDays: number }
export interface AnonymousStatus extends AnonymousConfig { usedBytes: number; files: number }

/** 访客看到的上传限制，随公开元数据返回。maxFileSize 为 0 表示不单独限制。 */
export interface AnonymousUploadInfo { maxFileSize: number; chunkSize: number; totalSize: number; usedBytes: number; retentionDays: number }

export const ANONYMOUS_PAGE = '/anonymous'
export const ANONYMOUS_UPLOAD = '/api/anonymous/upload/'
export const anonymousUrl = () => location.origin + ANONYMOUS_PAGE

export const anonymousApi = {
  get: () => request<AnonymousStatus>('GET', '/api/admin/anonymous'),
  /** 确保存储目录存在并返回其路径，供跳转到文件管理前调用。 */
  openFolder: () => request<{ path: string }>('POST', '/api/admin/anonymous/folder'),
  set: (c: AnonymousConfig) => request<AnonymousStatus>('PUT', '/api/admin/anonymous', c),
}
