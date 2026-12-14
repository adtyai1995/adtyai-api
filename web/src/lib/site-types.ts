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

/** Server-paged list (common.PageInfo). */
export type SitePage<T> = {
  page: number
  page_size: number
  total: number
  items: T[] | null
}

/** Alias used by site-owner and staff endpoints. */
export type OwnerPage<T> = SitePage<T>

export type SiteStatus =
  | 'pending'
  | 'active'
  | 'closing'
  | 'closed'
  | 'deleting'

export type OwnerSiteStatus = 'active' | 'closing'

export type SiteDomainRole = 'site' | 'base_url'

export type SiteDomainStatus = 'pending' | 'active' | 'failed' | 'removed'

/** A custom domain (model.AdtySiteDomain). */
export type SiteDomain = {
  managed_by?: 'owner' | 'platform'
  automation_state?: string
  desired_state?: string
  id: number
  hostname: string
  role: SiteDomainRole
  status: SiteDomainStatus
  ssl_status: string
  verify_records: string
  last_error: string
  edge_acme_alias?: string
  edge_cert_status?: string
  edge_cert_error?: string
  edge_cert_not_after?: number
  created_at: number
}

export const CHAT_FIELDS = [
  'chat_provider',
  'salesmartly_project',
  'tawk_property_id',
  'tawk_widget_id',
] as const

export type ChatSettings = Record<(typeof CHAT_FIELDS)[number], string>

/** Brand fields stored in site.brand JSON. */
export type AdminSiteBrand = Partial<ChatSettings> & {
  name?: string
  title?: string
  logo_url?: string
  favicon_url?: string
  notice?: string
  support_contact?: string
  wallet_notice?: string
  voucher_purchase_url?: string
  docs_url?: string
}

const ADMIN_BRAND_KEYS: ReadonlyArray<keyof AdminSiteBrand> = [
  'name',
  'title',
  'logo_url',
  'favicon_url',
  'notice',
  'support_contact',
  ...CHAT_FIELDS,
  'wallet_notice',
  'voucher_purchase_url',
  'docs_url',
]

/** Safely parses a site's brand JSON string into an AdminSiteBrand object. */
export function parseSiteBrand(brand: string | undefined): AdminSiteBrand {
  if (!brand) return {}
  try {
    const parsed: unknown = JSON.parse(brand)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {}
    }
    const record = parsed as Record<string, unknown>
    const out: AdminSiteBrand = {}
    for (const key of ADMIN_BRAND_KEYS) {
      const value = record[key]
      if (typeof value === 'string') {
        out[key] = value
      }
    }
    return out
  } catch {
    return {}
  }
}

/** Official remaining principal / permanent bonus projection of funding lots (DEC-001 USD). */
export type WalletLotProjection = {
  principal_quota: number
  bonus_quota: number
  total_quota: number
  principal_usd: string
  bonus_usd: string
  expiring_bonus_quota?: number
  expiring_bonus_usd?: string
  next_expires_at?: number
  total_usd: string
  source?: string
}

/** A customer as the site owner / staff sees it. */
export type OwnerCustomer = {
  id: number
  username: string
  email: string
  status: number
  group: string
  created_at: number
  balance?: number
  used_quota?: number
  wallet_lot_projection?: WalletLotProjection
  risk_flag?: 'self_use' | 'migration'
  reviewed: boolean
}

export type OwnerTopUp = {
  trade_no: string
  face_usd: string
  bonus_rate: string
  bonus_usd: string
  credit_quota: number
  method: string
  status: string
  created_at: number
}

/** Minimal site summary used by cross-feature pickers (e.g. margin vouchers). */
export type SitePickerSummary = {
  id: number
  status: SiteStatus
  subdomain: string
  root_domain: string
  host: string
  brand: string
  owner_user_id: number
  owner_username: string
}
