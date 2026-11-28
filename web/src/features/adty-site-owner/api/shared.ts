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

export const BASE = '/api/adty/site'
export const OWNER_PAGE_SIZE = 20

export const siteOwnerKeys = {
  all: ['adty-site-owner'] as const,
  site: ['adty-site-owner', 'site'] as const,
  stats: (from: string, to: string) =>
    ['adty-site-owner', 'stats', from, to] as const,
  list: (name: string, params: Record<string, unknown>) =>
    ['adty-site-owner', name, params] as const,
}

/** Header carrying a step-up proof for sensitive owner actions. */
export function proofHeaders(proof: string) {
  return {
    headers: { 'X-Security-Proof': proof },
    singleUseAuthorization: true,
  }
}

export function archivedQuery(siteId?: number) {
  return { archived_site_id: siteId }
}
