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
import { api, securityProofConfig } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  AdminSite,
  AdminSiteBrand,
  OpenSitePayload,
  ResellerEdgeDNSSync,
  ResellerEdgeProbe,
  ResellerEdgeStatus,
  SiteAudit,
  SiteCustomer,
  SitePage,
  SiteStatsResponse,
  SiteStatusChange,
  SitesOverview,
} from '../types'
import { BASE, SITE_ADMIN_PAGE_SIZE, type ApiResponse } from './shared'

export async function getSites(params: {
  p: number
  status?: string
  keyword?: string
  page_size?: number
  sort?: string
  order?: 'asc' | 'desc'
}): Promise<SitePage<AdminSite>> {
  const res = await api.get<ApiResponse<SitePage<AdminSite>>>(`${BASE}/sites`, {
    params: { page_size: SITE_ADMIN_PAGE_SIZE, ...params },
  })
  return requireServerSuccess(res.data).data
}

export async function getSitesOverview(): Promise<SitesOverview> {
  const res = await api.get<ApiResponse<SitesOverview>>(
    `${BASE}/sites/overview`
  )
  return requireServerSuccess(res.data).data
}

export async function getSiteStats(id: number): Promise<SiteStatsResponse> {
  const res = await api.get<ApiResponse<SiteStatsResponse>>(
    `${BASE}/sites/${id}/stats`
  )
  return requireServerSuccess(res.data).data
}

export type AdminSiteDomain = {
  close_action?: 'removed' | 'redirect_only'
  desired_state?: string
  role?: string
  managed_by?: string
  automation_state?: string
  ssl_status?: string
  last_error?: string
  edge_acme_alias?: string
  edge_cert_status?: string
  edge_cert_error?: string
  edge_cert_not_after?: number
  id: number
  hostname: string
  status: string
}

export async function checkDomainProvider(
  provider: 'cloudflare' | 'aliyun'
): Promise<void> {
  const res = await api.post(`${BASE}/reseller/domains/check/${provider}`)
  requireServerSuccess(res.data)
}

export async function retryDomainAutomation(id: number): Promise<void> {
  const res = await api.post(`${BASE}/sites/domains/${id}/retry`)
  requireServerSuccess(res.data)
}

export async function getResellerEdgeStatus(): Promise<ResellerEdgeStatus> {
  const res = await api.get<ApiResponse<ResellerEdgeStatus>>(
    `${BASE}/reseller/edge/status`
  )
  return requireServerSuccess(res.data).data
}

export async function setResellerEdgeFailover(
  failoverToCF: boolean
): Promise<{ failover_to_cf: boolean; dns_sync: ResellerEdgeDNSSync }> {
  const res = await api.post<
    ApiResponse<{ failover_to_cf: boolean; dns_sync: ResellerEdgeDNSSync }>
  >(`${BASE}/reseller/edge/failover`, { failover_to_cf: failoverToCF })
  return requireServerSuccess(res.data).data
}

export async function syncResellerEdgeDNS(): Promise<ResellerEdgeDNSSync> {
  const res = await api.post<ApiResponse<ResellerEdgeDNSSync>>(
    `${BASE}/reseller/edge/sync-dns`
  )
  return requireServerSuccess(res.data).data
}

export async function probeResellerEdge(): Promise<ResellerEdgeProbe> {
  const res = await api.post<ApiResponse<ResellerEdgeProbe>>(
    `${BASE}/reseller/edge/probe`
  )
  return requireServerSuccess(res.data).data
}

export async function retryResellerEdgeCert(certName = ''): Promise<void> {
  const res = await api.post<ApiResponse<{ queued: boolean }>>(
    `${BASE}/reseller/edge/cert/retry`,
    certName ? { cert_name: certName } : {}
  )
  requireServerSuccess(res.data)
}

export type AdminSenderDomain = {
  cleanup_error?: string
  retry_at?: number
  site_id: number
  domain: string
  status: string
}

export async function getSite(
  id: number,
  signal?: AbortSignal
): Promise<{
  site: AdminSite
  audits: SiteAudit[]
  domains: AdminSiteDomain[]
  sender_domains: AdminSenderDomain[]
}> {
  const res = await api.get<
    ApiResponse<{
      site: AdminSite
      audits: SiteAudit[]
      domains: AdminSiteDomain[]
      sender_domains: AdminSenderDomain[]
    }>
  >(`${BASE}/sites/${id}`, { signal, disableDuplicate: true })
  return requireServerSuccess(res.data).data
}

export async function disableSiteDomain(
  id: number,
  proofToken: string
): Promise<void> {
  const res = await api.delete<ApiResponse<unknown>>(
    `${BASE}/sites/domains/${id}`,
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function getSiteCustomers(
  id: number,
  p: number
): Promise<SitePage<SiteCustomer>> {
  const res = await api.get<ApiResponse<SitePage<SiteCustomer>>>(
    `${BASE}/sites/${id}/customers`,
    { params: { p, page_size: SITE_ADMIN_PAGE_SIZE } }
  )
  return requireServerSuccess(res.data).data
}

export async function createSite(
  body: OpenSitePayload,
  idempotencyKey: string | undefined,
  proofToken: string
): Promise<AdminSite> {
  const res = await api.post<ApiResponse<AdminSite>>(
    `${BASE}/sites`,
    body,
    securityProofConfig(
      proofToken,
      idempotencyKey
        ? { headers: { 'Idempotency-Key': idempotencyKey } }
        : undefined
    )
  )
  return requireServerSuccess(res.data).data
}

type DeleteSiteResult = {
  deleted: boolean
  mode: 'hard_deleted' | 'archived_hidden'
}

export async function deleteSite(
  id: number,
  reason: string | undefined,
  proofToken: string
): Promise<DeleteSiteResult> {
  const res = await api.delete<ApiResponse<DeleteSiteResult>>(
    `${BASE}/sites/${id}`,
    securityProofConfig(proofToken, { data: reason ? { reason } : {} })
  )
  return requireServerSuccess(res.data).data
}

export async function reviewSite(
  id: number,
  body: {
    approve: boolean
    cost_factor?: string
    note: string
  },
  proofToken: string
): Promise<AdminSite> {
  const res = await api.post<ApiResponse<AdminSite>>(
    `${BASE}/sites/${id}/review`,
    body,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}

// Updates return the base site, without the additional fields of the detail view.
type SiteUpdate = Omit<AdminSite, 'customers' | 'owner_username' | 'host'>

export async function adjustSite(
  id: number,
  body: {
    cost_factor?: string
    visibility?: string
    allowed_groups?: string
    contact_info?: string
    brand?: AdminSiteBrand
    expected_brand?: AdminSiteBrand
    home_page_content?: string
    seo_index?: boolean
    clear?: Array<'cost_factor' | 'allowed_groups'>
    reason: string
  },
  proofToken?: string
): Promise<SiteUpdate> {
  const res = await api.put<ApiResponse<SiteUpdate>>(
    `${BASE}/sites/${id}`,
    body,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function resumeSiteSettlement(
  id: number,
  body: { hold_code: string; reason: string },
  proofToken?: string
): Promise<SiteUpdate> {
  const res = await api.post<ApiResponse<SiteUpdate>>(
    `${BASE}/sites/${id}/settlement/resume`,
    body,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function setSiteStatus(
  id: number,
  body: SiteStatusChange,
  proofToken: string
): Promise<AdminSite> {
  const res = await api.put<ApiResponse<AdminSite>>(
    `${BASE}/sites/${id}/status`,
    body,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}

/** Takes the site's public notice down (site adjust permission); the rest of the brand stays. */
export async function clearSiteNotice(
  id: number,
  reason: string,
  proofToken: string
): Promise<{ site_id: number; cleared: boolean }> {
  const res = await api.delete<
    ApiResponse<{ site_id: number; cleared: boolean }>
  >(`${BASE}/sites/${id}/notice`, {
    ...securityProofConfig(proofToken),
    data: { reason },
  })
  return requireServerSuccess(res.data).data
}

export type CloseMailRecipient = {
  attempts?: {
    number: number
    provider: string
    outcome: string
    started_at: number
    provider_message_id?: string
  }[]
  id: number
  email: string
  status: string
  attempt_count: number
  last_error: string
}

type CloseMailBatch = {
  id: number
  revision: number
  execute_at: number
  retry_status: string
}

export async function getCloseMail(
  siteId: number,
  batch: number,
  page: number
) {
  const res = await api.get<
    ApiResponse<{
      batches: CloseMailBatch[]
      recipients: CloseMailRecipient[]
      batch_id: number
      total: number
    }>
  >(`${BASE}/sites/${siteId}/close-mail`, {
    params: { batch: batch || undefined, p: page, page_size: 20 },
  })
  return requireServerSuccess(res.data).data
}

export async function resolveCloseMail(
  siteId: number,
  row: CloseMailRecipient,
  decision: string,
  reason: string,
  proofToken: string
) {
  const res = await api.post<ApiResponse<null>>(
    `${BASE}/sites/${siteId}/close-mail`,
    { recipient_id: row.id, attempt: row.attempt_count, decision, reason },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}
