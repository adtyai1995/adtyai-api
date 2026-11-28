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

export const SITE_ADMIN_ROOT_KEY = ['adty-site-admin'] as const
export const SITE_OWNER_ROOT_KEY = ['adty-site-owner'] as const
export const ADMIN_REFERRAL_ROOT_KEY = ['admin-referral'] as const
export const PAYMENT_SCENES_QUERY_KEY = ['adty-payment-scenes'] as const
export const EPAY_CHANNELS_QUERY_KEY = ['adty-epay-channels'] as const

export const SITE_OWNER_BASE = '/api/adty/site'
export const OWNER_PAGE_SIZE = 20

export const siteOwnerKeys = {
  all: SITE_OWNER_ROOT_KEY,
  site: ['adty-site-owner', 'site'] as const,
  siteFor: (userId: number | undefined) =>
    ['adty-site-owner', 'site', userId] as const,
  stats: (from: string, to: string, userId?: number) =>
    ['adty-site-owner', 'stats', userId, from, to] as const,
  list: (name: string, params: Record<string, unknown>, userId?: number) =>
    ['adty-site-owner', name, userId, params] as const,
}
