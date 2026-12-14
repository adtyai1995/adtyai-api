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
import { useQuery } from '@tanstack/react-query'

import { useStatus } from '@/hooks/use-status'
import { api, type ApiResponse } from '@/lib/api'
import {
  getServerErrorStatus,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { subsiteDocument } from '@/lib/subsite-document'

/** Public site settings from GET /api/adty/site (adty task 8.3). */
export type AdtySite = {
  /** The host's current site, including 0 for the main site. Older servers omit it. */
  site_id?: number
  api_base_url: string
  support_email: string
  support_contact?: string
  telegram_url: string
  support_hours: string
  chat_provider?: string
  salesmartly_project?: string
  chat_origin?: string
  tawk_property_id: string
  tawk_widget_id: string
  /** Minimum top-up in USD (Top-up settings); missing on older servers. */
  min_topup?: number
  /** Optional notice banner rendered on the wallet page (R-32 #11). */
  wallet_notice?: string
  /** Optional external URL for purchasing redemption codes / vouchers (R-32 #11). */
  voucher_purchase_url?: string
}

export const adtySiteQueryKey = ['adty', 'site'] as const

async function getAdtySite(signal: AbortSignal): Promise<AdtySite | null> {
  try {
    const res = await api.get<ApiResponse<AdtySite>>('/api/adty/site', {
      signal,
      timeout: 10_000,
    })
    return requireServerSuccess(res.data).data
  } catch (error) {
    // A closed or unassigned host replaces the cached config. Transient errors
    // leave the last known result in place, including a previous removal.
    const status = getServerErrorStatus(error)
    if (status === 403 || status === 404) return null
    throw error
  }
}

/** Shared /api/adty/site query. Public pages read it, so failures stay silent. */
export function useAdtySite() {
  const query = useQuery({
    queryKey: adtySiteQueryKey,
    queryFn: ({ signal }) => getAdtySite(signal),
    // TanStack only cancels an in-flight GET on invalidation if cache data
    // exists. Seed an already stale null so even the first GET can be replaced.
    initialData: null,
    initialDataUpdatedAt: 0,
    select: (site) => site ?? undefined,
    staleTime: 60_000,
    retry: false,
    refetchOnWindowFocus: true,
    refetchOnReconnect: true,
    meta: { errorToast: false },
  })
  // The cache seed isn't a response. Keep the API address panel in its
  // loading state until the first request settles.
  if (!query.isFetched && query.isFetching) return { ...query, isLoading: true }
  return query
}

function readApiBaseUrlCandidate(record: unknown): string {
  if (!record || typeof record !== 'object') return ''
  const map = record as Record<string, unknown>
  for (const key of ['api_base_url', 'adty_api_base_url'] as const) {
    const value = map[key]
    if (typeof value === 'string' && value.trim()) {
      return value.trim()
    }
  }
  return ''
}

/**
 * The dedicated API calling address customers configure: never falls back to
 * the website/home domain origin or `server_address` because website domains
 * reject relay calls. No trailing slash.
 */
export function useApiBaseUrl(): string {
  const site = useAdtySite()
  const { status } = useStatus()
  // A confirmed removal takes precedence over the original document and status.
  if (!site.data && site.dataUpdatedAt > 0) return ''
  // An explicit empty string revokes the address even on the same host. Only
  // older responses that omit the field can use the document/status fallback.
  if (typeof site.data?.api_base_url === 'string') {
    return site.data.api_base_url.trim().replace(/\/+$/, '')
  }
  const siteId = site.data?.site_id
  const tenant = subsiteDocument()
  const statusSite = status?.adty_site ?? status?.data?.adty_site
  const statusApiBaseUrl =
    siteId === undefined || siteId === (statusSite?.id ?? 0)
      ? readApiBaseUrlCandidate(status) || readApiBaseUrlCandidate(status?.data)
      : ''
  const documentApiBaseUrl =
    siteId === undefined || String(siteId) === tenant?.id
      ? tenant?.api?.trim()
      : ''
  return (statusApiBaseUrl || documentApiBaseUrl || '').replace(/\/+$/, '')
}
