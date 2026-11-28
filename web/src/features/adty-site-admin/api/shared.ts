/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
export type ApiResponse<T> = { success: boolean; message?: string; data: T }

export const BASE = '/api/adty/admin'

/**
 * 服务端把空集合序列化成 null 或对象时，`data ?? []` 会把这个非数组原样返回，
 * 调用方一旦 `.map` 就整块白屏。列表只有数组才算数，其它形状一律按空列表处理。
 */
export function listOrEmpty<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : []
}

export const SITE_ADMIN_PAGE_SIZE = 20

export const siteAdminKeys = {
  all: ['adty-site-admin'] as const,
  settings: ['adty-site-admin', 'settings'] as const,
  edgeStatus: ['adty-site-admin', 'edge-status'] as const,
  site: (id: number) => ['adty-site-admin', 'site', id] as const,
  list: (name: string, params: Record<string, unknown>) =>
    ['adty-site-admin', name, params] as const,
}
