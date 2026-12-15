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
import { OWNER_PAGE_SIZE, SITE_OWNER_BASE } from '@/lib/adty-query-keys'
import { api, type ApiResponse } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

const BASE = SITE_OWNER_BASE

export type SiteReferralView = {
  revision: number
  available_earnings_usd?: string
  available_margin_usd?: string
  available_funding_usd?: string
  reserved_funding_usd?: string
  funding_status?: 'disabled' | 'ready' | 'paused'
  funding_pause_reason?: '' | 'insufficient_funding' | 'settlement_hold'
  funding_mode?: 'pre_cutover' | 'funded'
  invite_funding_started_at_us?: number
  cancel_window_minutes?: number | null
  observation_days: number | null
  cookie_ttl_days?: number | null
  self_invite_window_days?: number | null
  batch_register_threshold?: number | null
  batch_register_window_hours?: number | null
  min_usd: string | null
  fee_usd?: string | null
  usdt_network_fees?: Record<string, string>
  cny_rate: string | null
  withdraw_methods?: string[]
  withdraw_usdt_networks?: string[]
  rate_configured: boolean
  rate?: string
  enabled?: boolean
}

type SiteInvite = {
  id: number
  site_id: number
  inviter_id: number
  inviter_username?: string
  invitee_id: number
  invitee_username?: string
  rate: string
  risk_flag?: string
  created_at: number
}

export type SiteReferralOverview = {
  affiliates: number
  bindings: number
  pending: string
  available: string
  frozen: string
  withdrawn: string
  pending_coverage_count: number
  pending_withdrawals: number
}

export type SiteReferralAffiliateAction =
  | 'rate'
  | 'disable'
  | 'restore'
  | 'freeze_settlement'
  | 'restore_settlement'
  | 'freeze_withdrawal'
  | 'restore_withdrawal'

export type SiteReferralAffiliateItem = {
  user_id: number
  username: string
  display_name?: string
  invite_code?: string
  rate_override?: number | null
  status?: string
  settlement_enabled?: boolean
  withdrawal_enabled?: boolean
  risk_reason?: string
  risk_note?: string
  invite_count: number
  pending: string
  available: string
  frozen: string
  withdrawn: string
  total_earned: string
}

type SiteReferralAuditLogItem = {
  id: number
  site_id: number
  action: string
  operator_id: number
  operator_username?: string
  target_user_id: number
  target_username?: string
  reason: string
  old_value: string
  new_value: string
  ip: string
  created_at: number
}

export type SiteReferralCommissionItem = {
  id: number
  order_id: number
  trade_no: string
  inviter_id: number
  inviter_username: string
  invitee_id: number
  invitee_username: string
  order_amount_usd: string
  rate: string
  amount_usd: string
  covered_usd: string
  remaining_usd: string
  status: string
  coverage_status: string
  observation_days?: number
  covered_at?: number
  available_at?: number
  settle_at: number
  created_at: number
}

type SiteReferralPage<T> = {
  items: T[]
  total: number
  page: number
  page_size: number
}

export async function getOwnerSiteReferralOverview(): Promise<SiteReferralOverview> {
  const res = await api.get<ApiResponse<SiteReferralOverview>>(
    `${BASE}/referral/overview`
  )
  return requireServerSuccess(res.data).data
}

export async function getOwnerSiteReferralAffiliates(
  page = 1,
  pageSize = OWNER_PAGE_SIZE,
  q = ''
): Promise<SiteReferralPage<SiteReferralAffiliateItem>> {
  const res = await api.get<
    ApiResponse<SiteReferralPage<SiteReferralAffiliateItem>>
  >(`${BASE}/referral/affiliates`, {
    params: {
      page,
      p: page,
      page_size: pageSize,
      q: q.trim() || undefined,
    },
  })
  const data = requireServerSuccess(res.data).data
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    total: Number(data?.total) || 0,
    page: Number(data?.page) || page,
    page_size: Number(data?.page_size) || pageSize,
  }
}

export async function getOwnerSiteReferralCommissions(
  page = 1,
  pageSize = OWNER_PAGE_SIZE,
  status = '',
  q = '',
  inviterUserId?: number
): Promise<SiteReferralPage<SiteReferralCommissionItem>> {
  const res = await api.get<
    ApiResponse<SiteReferralPage<SiteReferralCommissionItem>>
  >(`${BASE}/referral/commissions`, {
    params: {
      page,
      p: page,
      page_size: pageSize,
      status: status.trim() || undefined,
      q: q.trim() || undefined,
      inviter_user_id:
        inviterUserId && inviterUserId > 0 ? inviterUserId : undefined,
    },
  })
  const data = requireServerSuccess(res.data).data
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    total: Number(data?.total) || 0,
    page: Number(data?.page) || page,
    page_size: Number(data?.page_size) || pageSize,
  }
}

export async function updateOwnerSiteReferralAffiliate(
  userId: number,
  body: {
    action: SiteReferralAffiliateAction
    rate?: number | null
    reason?: string
  },
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ updated: boolean }>>(
    `${BASE}/referral/affiliates/${userId}/update`,
    body,
    proofToken ? { headers: { 'X-Security-Proof': proofToken } } : undefined
  )
  requireServerSuccess(res.data)
}

export async function getOwnerSiteReferralAuditLogs(
  page = 1,
  pageSize = OWNER_PAGE_SIZE
): Promise<SiteReferralPage<SiteReferralAuditLogItem>> {
  const res = await api.get<
    ApiResponse<SiteReferralPage<SiteReferralAuditLogItem>>
  >(`${BASE}/referral/audit-logs`, {
    params: { page, p: page, page_size: pageSize },
  })
  const data = requireServerSuccess(res.data).data
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    total: Number(data?.total) || 0,
    page: Number(data?.page) || page,
    page_size: Number(data?.page_size) || pageSize,
  }
}

export async function getOwnerSiteReferral(): Promise<SiteReferralView> {
  const res = await api.get<ApiResponse<SiteReferralView>>(`${BASE}/referral`)
  return requireServerSuccess(res.data).data
}

type SiteMarketingField =
  | 'rate'
  | 'min_usd'
  | 'fee_usd'
  | 'cny_rate'
  | 'observation_days'
  | 'cookie_ttl_days'
  | 'cancel_window_minutes'
  | 'self_invite_window_days'
  | 'batch_register_threshold'
  | 'batch_register_window_hours'

export type SiteMarketingUpdate = Partial<
  Record<SiteMarketingField, string>
> & {
  enabled?: boolean
  expected_revision?: number
  usdt_network_fees?: Record<string, string>
  withdraw_methods?: string[]
  withdraw_usdt_networks?: string[]
}

export async function saveOwnerSiteReferral(
  fields: SiteMarketingUpdate,
  proofToken?: string
): Promise<void> {
  const res = await api.put<ApiResponse<{ saved: boolean }>>(
    `${BASE}/referral`,
    fields,
    proofToken ? { headers: { 'X-Security-Proof': proofToken } } : undefined
  )
  requireServerSuccess(res.data)
}

export async function resumeOwnerSiteReferral(
  proofToken: string
): Promise<void> {
  const res = await api.put<ApiResponse<{ enabled: boolean }>>(
    `${BASE}/referral/enabled`,
    { enabled: true },
    { headers: { 'X-Security-Proof': proofToken } }
  )
  requireServerSuccess(res.data)
}

export async function getOwnerSiteInvites(): Promise<SiteInvite[]> {
  const res = await api.get<ApiResponse<{ items?: SiteInvite[] }>>(
    `${BASE}/referral/invites`
  )
  return requireServerSuccess(res.data).data.items ?? []
}

export async function resumeOwnerSiteCoverage(
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ resumed: boolean }>>(
    `${BASE}/referral/cover-pending`,
    undefined,
    proofToken ? { headers: { 'X-Security-Proof': proofToken } } : undefined
  )
  requireServerSuccess(res.data)
}

export async function bindOwnerSiteInvite(
  inviterId: number,
  inviteeId: number,
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ bound: boolean }>>(
    `${BASE}/referral/invites`,
    { inviter_id: inviterId, invitee_id: inviteeId },
    proofToken ? { headers: { 'X-Security-Proof': proofToken } } : undefined
  )
  requireServerSuccess(res.data)
}
