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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  OwnerPage,
  OwnerSite,
  OwnerSiteTierProgress,
  PricingResult,
  SiteAuthConfigUpdate,
  SiteAuthConfigView,
  SiteBrand,
  SiteDomain,
  SiteDomainRole,
  SiteLegalDocs,
  SiteMailConfig,
  SiteMailConfigUpdate,
  SiteStats,
} from '../types'
import { BASE, OWNER_PAGE_SIZE, proofHeaders, type ApiResponse } from './shared'

type PriceRevision = {
  id: number
  site_id: number
  user_id: number
  actor_id: number
  actor_username?: string
  group: string
  model: string
  kind: string
  action: string
  version: number
  before: string
  after: string
  effective_at: number
  created_at: number
}

export async function getPricingHistory(
  page: number,
  customerId?: number
): Promise<OwnerPage<PriceRevision>> {
  const path = customerId
    ? `${BASE}/customers/${customerId}/pricing/history`
    : `${BASE}/pricing/history`
  const response = await api.get<ApiResponse<OwnerPage<PriceRevision>>>(path, {
    params: { p: page, page_size: OWNER_PAGE_SIZE },
  })
  return requireServerSuccess(response.data).data
}

export async function requestSiteClose(
  reason: string,
  proofToken: string
): Promise<{ id: number; close_requested_at: number }> {
  const res = await api.post<
    ApiResponse<{ id: number; close_requested_at: number }>
  >(`${BASE}/close`, { reason }, proofHeaders(proofToken))
  return requireServerSuccess(res.data).data
}

export async function getOwnerSite({
  signal,
}: { signal?: AbortSignal } = {}): Promise<OwnerSite> {
  const res = await api.get<ApiResponse<OwnerSite>>(`${BASE}/self`, {
    signal,
    disableDuplicate: true,
  })
  return requireServerSuccess(res.data).data
}

export async function getOwnerSiteTierProgress(): Promise<OwnerSiteTierProgress> {
  const res = await api.get<ApiResponse<OwnerSiteTierProgress>>(
    `${BASE}/tier-progress`
  )
  return requireServerSuccess(res.data).data
}

/** A committed PUT can confirm the settings even when pricing or domains cannot be read. */
export type OwnerSiteSave =
  | OwnerSite
  | (Pick<
      OwnerSite,
      | 'id'
      | 'status'
      | 'brand'
      | 'seo_index'
      | 'home_page_content'
      | 'legal_docs'
    > & { refresh_required: true })

/** Brand, custom home page, legal docs, and the SEO switch do not need verification. */
export async function saveOwnerSite(body: {
  brand?: Partial<SiteBrand>
  expected_brand?: Partial<SiteBrand>
  seo_index?: boolean
  home_page_content?: string
  legal_docs?: SiteLegalDocs
}): Promise<OwnerSiteSave> {
  const res = await api.put<ApiResponse<OwnerSiteSave>>(`${BASE}/self`, body)
  return requireServerSuccess(res.data).data
}

/** One payment-method recharge bonus rule for this site. */
export async function saveOwnerSiteMethodBonus(
  method: string,
  enabled: boolean,
  rate: string,
  proof: string,
  confirmHighBonus = false
): Promise<void> {
  const payload: {
    method: string
    enabled: boolean
    rate: string
    confirm_high_bonus?: boolean
  } = { method, enabled, rate }
  if (confirmHighBonus) {
    payload.confirm_high_bonus = true
  }
  const res = await api.put<ApiResponse<{ site_id: number }>>(
    `${BASE}/bonus-methods`,
    payload,
    proofHeaders(proof)
  )
  requireServerSuccess(res.data)
}

export async function getOwnerStats(
  from: string,
  to: string
): Promise<SiteStats> {
  const res = await api.get<ApiResponse<SiteStats>>(`${BASE}/stats`, {
    params: { from: from || undefined, to: to || undefined },
  })
  return requireServerSuccess(res.data).data
}

export async function getArchivedWebsiteDomains(siteId: number) {
  const res = await api.get<ApiResponse<{ id: number; hostname: string }[]>>(
    `${BASE}/archived-sites/${siteId}/domains`
  )
  return requireServerSuccess(res.data).data ?? []
}

export async function removeArchivedDomain(
  siteId: number,
  id: number,
  proof: string
) {
  const res = await api.delete<ApiResponse<unknown>>(
    `${BASE}/archived-sites/${siteId}/domains/${id}`,
    proofHeaders(proof)
  )
  requireServerSuccess(res.data)
}

export async function getArchivedSites() {
  const res = await api.get<
    ApiResponse<
      {
        id: number
        subdomain: string
        root_domain: string
        closed_at: number
      }[]
    >
  >(`${BASE}/archived-sites`)
  return requireServerSuccess(res.data).data ?? []
}

/** Proof: action `pricing`, target 0 (site-wide) or the customer id. */
export async function savePricing(
  body: {
    default_markup?: string
    clear_default?: boolean
    group_markups?: Record<string, string>
    model_markups?: Record<string, string>
    expected_version: number
  },
  proof: string,
  customerId?: number
): Promise<PricingResult> {
  const path = customerId
    ? `${BASE}/customers/${customerId}/pricing`
    : `${BASE}/pricing`
  const res = await api.put<ApiResponse<PricingResult>>(
    path,
    body,
    proofHeaders(proof)
  )
  return requireServerSuccess(res.data).data
}

/**
 * Binds a custom domain. `role` says what the domain is for:
 * `site` serves the whole site (pages, sign-in, top-up); `base_url` serves only
 * the relay (`/v1` …) so the address a customer pastes into a client is a pure API.
 */
export async function addDomain(
  hostname: string,
  role: SiteDomainRole = 'site'
): Promise<SiteDomain> {
  const res = await api.post<ApiResponse<SiteDomain>>(`${BASE}/domains`, {
    hostname,
    role,
  })
  return requireServerSuccess(res.data).data
}

/** Atomically binds both custom domains (site + base_url) in one submission. */
export async function addDomainPair(
  siteHostname: string,
  apiHostname: string
): Promise<SiteDomain[]> {
  const res = await api.post<ApiResponse<SiteDomain[]>>(
    `${BASE}/domains/pair`,
    {
      site_hostname: siteHostname,
      api_hostname: apiHostname,
    }
  )
  return requireServerSuccess(res.data).data ?? []
}

export async function getOwnerSiteMailConfig(): Promise<SiteMailConfig> {
  const res = await api.get<ApiResponse<SiteMailConfig>>(`${BASE}/mail-config`)
  return requireServerSuccess(res.data).data
}

/** Proof: action `mail.config`, target = site id. */
export async function saveOwnerSiteMailConfig(
  body: SiteMailConfigUpdate,
  proof?: string
): Promise<SiteMailConfig> {
  const res = await api.put<ApiResponse<SiteMailConfig>>(
    `${BASE}/mail-config`,
    body,
    proof ? proofHeaders(proof) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function testOwnerSiteMailConfig(to: string): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(`${BASE}/mail-config/test`, {
    to,
  })
  requireServerSuccess(res.data)
}

export async function getOwnerSiteAuthConfig(): Promise<SiteAuthConfigView> {
  const res = await api.get<ApiResponse<SiteAuthConfigView>>(
    `${BASE}/auth-config`
  )
  return requireServerSuccess(res.data).data
}

/** Proof: action `auth.config`, target = site id. */
export async function saveOwnerSiteAuthConfig(
  body: SiteAuthConfigUpdate,
  proof?: string
): Promise<SiteAuthConfigView> {
  const res = await api.put<ApiResponse<SiteAuthConfigView>>(
    `${BASE}/auth-config`,
    body,
    proof ? proofHeaders(proof) : undefined
  )
  return requireServerSuccess(res.data).data
}

type DomainCheckMode = 'dns' | 'edge_cert'

/** Triggers an immediate DNS or edge certificate check for one custom domain. */
export async function checkDomainNow(
  id: number,
  mode?: DomainCheckMode
): Promise<SiteDomain> {
  const res = await api.post<ApiResponse<SiteDomain>>(
    `${BASE}/domains/${id}/check`,
    mode ? { mode } : undefined
  )
  return requireServerSuccess(res.data).data
}

/** Proof: action `domain.delete`, target = domain id. */
export async function removeDomain(id: number, proof: string): Promise<void> {
  const res = await api.delete<ApiResponse<unknown>>(
    `${BASE}/domains/${id}`,
    proofHeaders(proof)
  )
  requireServerSuccess(res.data)
}

/** Uploads a brand image (PNG, JPEG or WebP, up to 200 KB) and returns its address. */
export async function uploadLogo(file: File): Promise<string> {
  const form = new FormData()
  form.append('file', file)
  const res = await api.post<ApiResponse<{ url: string }>>(`${BASE}/logo`, form)
  return requireServerSuccess(res.data).data.url
}

export type ExportKind = 'earnings' | 'stats' | 'customers'

/** Fetches a CSV export (dashboard auth is a bearer token, so a plain link would not be signed in). */
export async function downloadExport(kind: ExportKind): Promise<void> {
  const res = await api.get<Blob>(`${BASE}/export`, {
    params: { kind },
    responseType: 'blob',
  })
  const contentType = String(
    res.headers?.['content-type'] ?? res.data?.type ?? ''
  ).toLowerCase()
  if (
    contentType.includes('application/json') ||
    contentType.includes('+json')
  ) {
    const rawText = await res.data.text()
    let parsed: unknown = null
    try {
      parsed = JSON.parse(rawText)
    } catch {
      // Fall through to generic failure below.
    }
    if (parsed && typeof parsed === 'object') {
      requireServerSuccess(parsed as ApiResponse<unknown>)
    }
    throw new Error(rawText || 'Export failed')
  }
  const url = URL.createObjectURL(res.data)
  const link = document.createElement('a')
  link.href = url
  link.download = `site-${kind}.csv`
  document.body.appendChild(link)
  link.click()
  link.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}
