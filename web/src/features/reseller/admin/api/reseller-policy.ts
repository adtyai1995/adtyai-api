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
import i18next from 'i18next'

import { api, securityProofConfig } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  AdminSite,
  AdminSitePartnerEarningItem,
  AdminSitePartnerEarningRole,
  AdminSiteTierPrincipalAdjustResult,
  AdminSiteTierPrincipalView,
  ApprovePartnerLeadPayload,
  FlaggedCustomer,
  PartnerLeadItem,
  ResellerSettings,
  ResellerSettingsUpdate,
  ResellerUsage,
  SitePage,
  SiteReport,
  SiteTier,
  TierPrincipalAdjustMode,
} from '../types'
import {
  BASE,
  listOrEmpty,
  SITE_ADMIN_PAGE_SIZE,
  type ApiResponse,
} from './shared'

export async function getAdminSiteInviteBatchPolicy(): Promise<{
  configured: boolean
  threshold?: string
  window_hours?: string
}> {
  const res = await api.get<
    ApiResponse<{
      configured: boolean
      threshold?: string
      window_hours?: string
    }>
  >(`${BASE}/site-referral/batch-policy`)
  return requireServerSuccess(res.data).data
}

export async function saveAdminSiteInviteBatchPolicy(
  threshold: string,
  windowHours: string,
  proofToken: string
): Promise<void> {
  const res = await api.put<ApiResponse<{ saved: boolean }>>(
    `${BASE}/site-referral/batch-policy`,
    { threshold, window_hours: windowHours },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function getFlaggedCustomers(
  p: number
): Promise<SitePage<FlaggedCustomer>> {
  const res = await api.get<ApiResponse<SitePage<FlaggedCustomer>>>(
    `${BASE}/sites/flagged-customers`,
    { params: { p, page_size: SITE_ADMIN_PAGE_SIZE } }
  )
  return requireServerSuccess(res.data).data
}

export async function getSiteReports(p: number): Promise<SitePage<SiteReport>> {
  const res = await api.get<ApiResponse<SitePage<SiteReport>>>(
    `${BASE}/sites/reports`,
    { params: { p, page_size: SITE_ADMIN_PAGE_SIZE, status: 'pending' } }
  )
  return requireServerSuccess(res.data).data
}

export async function reviewFlaggedCustomer(
  userId: number,
  convertSkipped: boolean
): Promise<{ user_id: number; reviewed: boolean }> {
  const res = await api.post<
    ApiResponse<{ user_id: number; reviewed: boolean }>
  >(`${BASE}/sites/customers/${userId}/review`, {
    convert_skipped: convertSkipped,
  })
  return requireServerSuccess(res.data).data
}

export async function handleSiteReport(
  id: number,
  body: { status: 'resolved' | 'dismissed'; note: string }
): Promise<SiteReport> {
  const res = await api.post<ApiResponse<SiteReport>>(
    `${BASE}/sites/reports/${id}/handle`,
    body
  )
  return requireServerSuccess(res.data).data
}

export async function getResellerUsage(): Promise<ResellerUsage> {
  const res = await api.get<ApiResponse<ResellerUsage>>(
    `${BASE}/reseller/usage`
  )
  return requireServerSuccess(res.data).data
}

function readResellerSettings(
  response: ApiResponse<ResellerSettings>,
  status: number
) {
  if (
    typeof response !== 'object' ||
    !response ||
    typeof response.success !== 'boolean'
  ) {
    throw new Error(
      i18next.t('Settings response could not be read (HTTP {{status}})', {
        status,
      })
    )
  }
  return requireServerSuccess(response).data
}

export async function getResellerSettings(): Promise<ResellerSettings> {
  const res = await api.get<ApiResponse<ResellerSettings>>(
    `${BASE}/reseller/settings`
  )
  return readResellerSettings(res.data, res.status)
}

export async function saveResellerSettings(
  body: ResellerSettingsUpdate,
  proofToken: string
): Promise<ResellerSettings> {
  const res = await api.put<ApiResponse<ResellerSettings>>(
    `${BASE}/reseller/settings`,
    body,
    securityProofConfig(proofToken)
  )
  return readResellerSettings(res.data, res.status)
}

export type { SiteTier } from '../types'

export async function getSiteTiers(): Promise<SiteTier[]> {
  const res = await api.get<ApiResponse<SiteTier[]>>(`${BASE}/reseller/tiers`)
  return listOrEmpty(requireServerSuccess(res.data).data)
}

/** Create and edit have separate conflict and missing-level semantics. */
export async function saveSiteTier(
  tier: SiteTier,
  create: boolean,
  proofToken: string
): Promise<SiteTier[]> {
  const res = await api[create ? 'post' : 'patch']<ApiResponse<SiteTier[]>>(
    `${BASE}/reseller/tiers`,
    {
      tiers: [tier],
    },
    securityProofConfig(proofToken)
  )
  return listOrEmpty(requireServerSuccess(res.data).data)
}

export async function setSiteTierAssignment(
  siteId: number,
  code: string,
  mode: 'auto' | 'manual',
  proofToken: string
): Promise<void> {
  const res = await api.put<ApiResponse<unknown>>(
    `${BASE}/sites/${siteId}/tier`,
    { code, mode },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function getAdminSiteTierPrincipal(
  siteId: number,
  page = 1,
  pageSize = 10
): Promise<AdminSiteTierPrincipalView> {
  const res = await api.get<ApiResponse<AdminSiteTierPrincipalView>>(
    `${BASE}/sites/${siteId}/tier-principal`,
    { params: { p: page, page_size: pageSize } }
  )
  const data = requireServerSuccess(res.data).data
  return { ...data, items: listOrEmpty(data.items) }
}

export async function adjustAdminSiteTierPrincipal(
  siteId: number,
  body: {
    mode: TierPrincipalAdjustMode
    amount_usd: string
    reason: string
  },
  idempotencyKey: string,
  proofToken: string
): Promise<AdminSiteTierPrincipalAdjustResult> {
  const res = await api.post<ApiResponse<AdminSiteTierPrincipalAdjustResult>>(
    `${BASE}/sites/${siteId}/tier-principal`,
    { ...body, idempotency_key: idempotencyKey },
    securityProofConfig(proofToken, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
  )
  return requireServerSuccess(res.data).data
}

export async function getPartnerLeads(params: {
  status?: string
  page?: number
  page_size?: number
}): Promise<SitePage<PartnerLeadItem>> {
  const res = await api.get<ApiResponse<SitePage<PartnerLeadItem>>>(
    `${BASE}/partner-leads`,
    {
      params: {
        status:
          params.status && params.status !== 'all' ? params.status : undefined,
        p: params.page ?? 1,
        page_size: params.page_size ?? SITE_ADMIN_PAGE_SIZE,
      },
    }
  )
  return requireServerSuccess(res.data).data
}

export async function approvePartnerLead(
  leadId: number,
  payload: ApprovePartnerLeadPayload,
  idempotencyKey: string,
  proofToken: string
): Promise<AdminSite> {
  const res = await api.post<ApiResponse<AdminSite>>(
    `${BASE}/partner-leads/${leadId}/approve`,
    payload,
    securityProofConfig(proofToken, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
  )
  return requireServerSuccess(res.data).data
}

export async function rejectPartnerLead(
  id: number,
  review_note: string,
  proofToken?: string
): Promise<PartnerLeadItem> {
  const res = await api.post<ApiResponse<PartnerLeadItem>>(
    `${BASE}/partner-leads/${id}/reject`,
    { review_note },
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function getAdminSitePartnerEarnings(
  siteId: number,
  role: AdminSitePartnerEarningRole,
  page: number,
  pageSize: number
): Promise<SitePage<AdminSitePartnerEarningItem>> {
  const res = await api.get<ApiResponse<SitePage<AdminSitePartnerEarningItem>>>(
    `${BASE}/sites/${siteId}/partner-earnings`,
    {
      params: { role, p: page, page_size: pageSize },
    }
  )
  const data = requireServerSuccess(res.data).data
  return { ...data, items: listOrEmpty(data.items) }
}

export async function voidAdminPartnerCommission(
  commissionId: number,
  reason: string,
  proofToken: string
): Promise<{ id: number; status: string }> {
  const res = await api.post<ApiResponse<{ id: number; status: string }>>(
    `${BASE}/partner-commissions/${commissionId}/void`,
    { reason },
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}

export async function updateSitePartnerReferral(
  siteId: number,
  payload: {
    bind_referrer_site_id?: number
    bind_referrer_code?: string
    rate_percent?: string
    clear_rate?: boolean
    stop?: boolean
    void_pending?: boolean
    reason?: string
  },
  proofToken: string
): Promise<AdminSite> {
  const res = await api.put<ApiResponse<AdminSite>>(
    `${BASE}/sites/${siteId}/partner-referral`,
    payload,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}
