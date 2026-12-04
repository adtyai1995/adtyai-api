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
import type {
  ReferralAffiliate,
  ReferralCommission,
  ReferralPage,
  ReferralWithdrawal,
} from '@/features/referral/types'
import { api, securityProofConfig } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

type ApiResponse<T> = { success: boolean; message?: string; data: T }

const BASE = '/api/user/admin/referral'
export const ADMIN_REFERRAL_PAGE_SIZE = 20

export const adminReferralKeys = {
  all: ['admin-referral'] as const,
  badges: ['admin-referral', 'badges'] as const,
  overview: ['admin-referral', 'overview'] as const,
  settings: ['admin-referral', 'settings'] as const,
  list: (name: string, params: Record<string, unknown>) =>
    ['admin-referral', name, params] as const,
}

export type ReferralBadges = {
  pending_withdrawals: number
  approved_withdrawals: number
  total: number
}

export type ReferralOverview = {
  affiliates: number
  bindings: number
  pending: string
  available: string
  frozen: string
  withdrawn: string
}

/** Money settings are null when unset (adty convention I). */
export type ReferralSettings = {
  enabled: boolean
  default_rate: number | null
  cookie_ttl_days: number
  freeze_days: number
  min_withdraw_usd: number | null
  usdt_withdraw_fee?: number | null
  usdt_network_fees?: Record<string, string>
  withdraw_methods: string[]
  withdraw_usdt_networks: string[]
  cancel_window_minutes: number
  withdraw_cny_rate: string
  withdraw_cny_rate_updated_at: number
  self_invite_window_days: number
  batch_register_threshold: number
  batch_register_window_hours: number
}

export type ReferralSettingsUpdate = Partial<
  Omit<
    ReferralSettings,
    'default_rate' | 'min_withdraw_usd' | 'usdt_withdraw_fee'
  >
> & {
  usdt_network_fee_changes?: Record<string, string>
  expected_usdt_network_fees?: Record<string, string>
  default_rate?: number
  min_withdraw_usd?: number
  usdt_withdraw_fee?: number
  clear?: Array<
    | 'default_rate'
    | 'min_withdraw_usd'
    | 'usdt_withdraw_fee'
    | 'withdraw_cny_rate'
  >
}

export type AffiliateAction =
  | 'rate'
  | 'disable'
  | 'restore'
  | 'freeze_settlement'
  | 'restore_settlement'
  | 'freeze_withdrawal'
  | 'restore_withdrawal'
  | 'restore_referral'
  | 'adjust'

async function getPage<T>(
  path: string,
  params: Record<string, unknown>
): Promise<ReferralPage<T>> {
  const res = await api.get<ApiResponse<ReferralPage<T>>>(BASE + path, {
    params: { page_size: ADMIN_REFERRAL_PAGE_SIZE, ...params },
  })
  return requireServerSuccess(res.data).data
}

async function post(
  path: string,
  body: unknown,
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<null>>(
    BASE + path,
    body,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  requireServerSuccess(res.data)
}

export async function getReferralBadges(): Promise<ReferralBadges> {
  const res = await api.get<ApiResponse<ReferralBadges>>(`${BASE}/badges`)
  return requireServerSuccess(res.data).data
}

export async function getReferralOverview(): Promise<ReferralOverview> {
  const res = await api.get<ApiResponse<ReferralOverview>>(`${BASE}/overview`)
  return requireServerSuccess(res.data).data
}

export type AdminReferralAffiliate = ReferralAffiliate & {
  username?: string
}

export type AdminReferralWithdrawal = ReferralWithdrawal & {
  username?: string
  reviewed_by?: number
  reviewed_by_username?: string
  rejected_by?: number
  rejected_by_username?: string
  canceled_by?: number
  canceled_by_username?: string
  paid_by?: number
  paid_by_username?: string
}

export type AdminReferralCommissionProgramKind =
  | 'main_referral'
  | 'site_invite_closed'

export type AdminReferralCommission = ReferralCommission & {
  site_id?: number
  affiliate_user_id: number
  affiliate_username?: string
  invitee_username?: string
  source_type?: string
  source_order_id?: number
  order_type?: string
  paid_amount?: number
  paid_currency?: string
  settlement_currency?: string
  settlement_fx_rate?: number
  settlement_base_amount?: number
  available_at?: number
  frozen_at?: number
  withdrawal_id?: number
  updated_at?: number
}

export type AdminReferralCommissionsParams = {
  p?: number
  page_size?: number
  program_kind?: AdminReferralCommissionProgramKind
  site_id?: number
  status?: string
  affiliate_id?: number
  affiliate_user_id?: number
  q?: string
}

export const getAffiliates = (params: { p: number; keyword?: string }) =>
  getPage<AdminReferralAffiliate>('/affiliates', params)

export const getAdminWithdrawals = (params: { p: number; status?: string }) =>
  getPage<AdminReferralWithdrawal>('/withdrawals', params)

export const fetchAdminReferralCommissions = (
  params: AdminReferralCommissionsParams
) =>
  getPage<AdminReferralCommission>('/commissions', {
    p: params.p ?? 1,
    page_size: params.page_size ?? ADMIN_REFERRAL_PAGE_SIZE,
    program_kind: params.program_kind || undefined,
    site_id: params.site_id || undefined,
    status: params.status?.trim() || undefined,
    affiliate_id: params.affiliate_id || undefined,
    affiliate_user_id: params.affiliate_user_id || undefined,
    q: params.q?.trim() || undefined,
  })

export const updateAffiliate = (
  userId: number,
  body: {
    action: AffiliateAction
    rate?: number | null
    amount?: string
    reason?: string
    idempotency_key?: string
  },
  proofToken: string
) => post(`/affiliates/${userId}/update`, body, proofToken)

export const reviewWithdrawal = (
  id: number,
  body: { approve: boolean; reason: string },
  proofToken: string
) => post(`/withdrawals/${id}/review`, body, proofToken)

export const payWithdrawal = (
  id: number,
  body: { txn_no: string; proof_url: string; note: string },
  proofToken: string
) => post(`/withdrawals/${id}/pay`, body, proofToken)

export const releaseAdminReferralCommission = (
  id: number,
  reason: string | undefined,
  proofToken: string
) =>
  post(
    `/commissions/${id}/release`,
    { reason: reason?.trim() || '' },
    proofToken
  )

export const voidAdminReferralCommission = (
  id: number,
  reason: string | undefined,
  proofToken: string
) =>
  post(`/commissions/${id}/void`, { reason: reason?.trim() || '' }, proofToken)

export const runSettlement = (proofToken: string) =>
  post('/settlements/run', {}, proofToken)

/** One referral admin action (model.ReferralAdminAuditLog). */
export type ReferralAuditLog = {
  id: number
  action: string
  target_user_id: number
  target_username?: string
  affiliate_id: number
  admin_user_id: number
  admin_username?: string
  reason: string
  ip: string
  user_agent: string
  old_value: string
  new_value: string
  created_at: number
}

export const getReferralAuditLogs = (params: { p: number }) =>
  getPage<ReferralAuditLog>('/audit-logs', params)

export async function getReferralSettings(): Promise<ReferralSettings> {
  const res = await api.get<ApiResponse<ReferralSettings>>(`${BASE}/settings`)
  return requireServerSuccess(res.data).data
}

export async function saveReferralSettings(
  body: ReferralSettingsUpdate,
  proofToken: string
): Promise<ReferralSettings> {
  const res = await api.put<ApiResponse<ReferralSettings>>(
    `${BASE}/settings`,
    body,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}
