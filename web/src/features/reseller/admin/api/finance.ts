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

import type { SiteWalletLedgerPage } from '@/features/reseller/shared/site-wallet-labels'
import { api, securityProofConfig } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { HourlySettlementRunResult } from '../types'
import { BASE, listOrEmpty, type ApiResponse } from './shared'

type SiteDebtAllocation = { offset_id: number; amount_usd: string }
export type SiteDebtRepaymentRequest = {
  proof: string
  reason: string
  idempotency_key: string
  allocations: SiteDebtAllocation[]
}
export type ClosedSiteDebtState = {
  offsets: {
    id: number
    scope: string
    owner_key: string
    pending_negative_usd: string
  }[]
  repayments: {
    id: number
    amount_usd: string
    proof: string
    reason: string
    created_at: number
  }[]
  requested_repayment?: { id: number } | null
}

export async function getAdminSiteDebt(
  siteId: number,
  key?: string
): Promise<ClosedSiteDebtState> {
  const res = await api.get<ApiResponse<ClosedSiteDebtState>>(
    `${BASE}/sites/${siteId}/debt-repayments`,
    key
      ? { headers: { 'Idempotency-Key': key }, disableDuplicate: true }
      : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function recordAdminSiteDebtRepayment(
  siteId: number,
  body: SiteDebtRepaymentRequest,
  proofToken: string
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/sites/${siteId}/debt-repayments`,
    body,
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function getAdminWithdrawRules() {
  const res = await api.get<
    ApiResponse<{
      revision: number
      min_usd?: string
      networks: string[]
      usdt_network_fees: Record<string, string>
    }>
  >(`${BASE}/site-withdrawals/rules`)
  return requireServerSuccess(res.data).data
}

export async function saveAdminWithdrawRules(
  body: {
    expected_revision: number
    min_usd: string
    networks: string[]
    usdt_network_fees: Record<string, string>
  },
  proofToken: string
): Promise<void> {
  const res = await api.put<ApiResponse<{ saved: boolean }>>(
    `${BASE}/site-withdrawals/rules`,
    body,
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

type AdminWallet = {
  id: number
  kind: string
  balance: string
  frozen_usd?: string
  excess_frozen_usd?: string
  cycle_tier_usd: string
  cycle_used_usd: string
}

type AnomalyDisposition = {
  id: number
  kind: string
  ref: string
  status: string
  note: string
  operator_id: number
  operator_username?: string
  site_id?: number
  team_id?: number
  account_id?: number
  account_username?: string
  order_ref?: string
  difference?: string
  evidence?: string
  created_at?: number
}

export async function getAdminSiteWallets(
  siteId: number
): Promise<AdminWallet[]> {
  const res = await api.get<ApiResponse<AdminWallet[]>>(
    `${BASE}/sites/${siteId}/wallets`
  )
  return listOrEmpty(requireServerSuccess(res.data).data)
}

export async function creditAdminSiteMargin(
  siteId: number,
  body: { amount_usd: string; reason: string },
  idempotencyKey: string,
  proofToken: string
): Promise<{
  credited: boolean
  ledger_id: number
  balance: string
  balance_before: string
  balance_after: string
}> {
  const res = await api.post<
    ApiResponse<{
      credited: boolean
      ledger_id: number
      balance: string
      balance_before: string
      balance_after: string
    }>
  >(
    `${BASE}/sites/${siteId}/margin`,
    body,
    securityProofConfig(proofToken, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
  )
  return requireServerSuccess(res.data).data
}

export async function debitAdminSiteMargin(
  siteId: number,
  body: { amount_usd: string; reason: string },
  idempotencyKey: string,
  proofToken: string
): Promise<{
  debited: boolean
  ledger_id: number
  balance: string
  balance_before: string
  balance_after: string
}> {
  const res = await api.post<
    ApiResponse<{
      debited: boolean
      ledger_id: number
      balance: string
      balance_before: string
      balance_after: string
    }>
  >(
    `${BASE}/sites/${siteId}/margin/debit`,
    body,
    securityProofConfig(proofToken, {
      headers: { 'Idempotency-Key': idempotencyKey },
    })
  )
  return requireServerSuccess(res.data).data
}

/** Root only: every wallet kind of one site, newest first. */
export async function getAdminSiteWalletLedger(
  siteId: number,
  kind: string,
  page: number,
  pageSize: number
): Promise<SiteWalletLedgerPage> {
  const res = await api.get<ApiResponse<SiteWalletLedgerPage>>(
    `${BASE}/sites/${siteId}/wallet-ledgers`,
    { params: { kind: kind || undefined, p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data
}

export async function getAdminAnomalyDispositions(
  siteId: number,
  filters: {
    status: string
    kind: string
    order_ref: string
    p: number
    page_size: number
  }
): Promise<{ items: AnomalyDisposition[]; total: number }> {
  const res = await api.get<
    ApiResponse<{ items: AnomalyDisposition[]; total: number }>
  >(`${BASE}/fund-anomalies/dispositions`, {
    params: { site_id: siteId, ...filters },
  })
  return requireServerSuccess(res.data).data
}

export async function reviewAdminAnomalyDisposition(
  id: number,
  status: 'reviewing' | 'closed',
  note: string,
  proofToken: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ reviewed: boolean }>>(
    `${BASE}/fund-anomalies/dispositions/${id}/review`,
    { status, note },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function getAdminFundAnomalies(siteId: number): Promise<string[]> {
  const res = await api.get<ApiResponse<{ kinds?: string[] }>>(
    `${BASE}/fund-anomalies`,
    { params: { site_id: siteId } }
  )
  return requireServerSuccess(res.data).data.kinds ?? []
}

export async function getAdminSiteCommissionMargin(
  siteId: number
): Promise<{ allowed: boolean }> {
  const res = await api.get<ApiResponse<{ site_id: number; allowed: boolean }>>(
    `${BASE}/sites/${siteId}/commission-margin`
  )
  return requireServerSuccess(res.data).data
}

export async function saveAdminSiteCommissionMargin(
  siteId: number,
  allowed: boolean,
  proofToken: string
): Promise<void> {
  const res = await api.put<ApiResponse<{ site_id: number; allowed: boolean }>>(
    `${BASE}/sites/${siteId}/commission-margin`,
    { allowed },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

/** One site earnings withdrawal or margin refund in Root's review list. Amounts are USD. */
export type AdminSiteWithdrawal = {
  attempt_number: number
  attempt_open: boolean
  id: number
  domain?: string
  site_id: number
  owner_user_id: number
  owner_username?: string
  subdomain: string
  amount_usd: string
  fee_usd: string
  net_usd: string
  platform_supplement_usd?: string
  method: string
  network: string
  account_no: string
  account_name: string
  qr_image_url?: string
  rate: string
  payout_amount: string
  payout_currency: string
  status: string
  tx_id: string
  proof_note: string
  reviewer_id: number
  reviewed_at: number
  paid_at: number
  created_at: number
}

export async function getAdminSiteWithdrawals(
  status: string,
  page: number,
  pageSize: number
): Promise<{ total: number; items: AdminSiteWithdrawal[] }> {
  const res = await api.get<
    ApiResponse<{ total: number; items: AdminSiteWithdrawal[] }>
  >(`${BASE}/site-withdrawals`, {
    params: { status: status || undefined, p: page, page_size: pageSize },
  })
  return requireServerSuccess(res.data).data
}

export async function markSiteWithdrawalPaying(
  id: number,
  attempt: number,
  proofToken: string
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/site-withdrawals/${id}/paying`,
    { attempt_number: attempt },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function recallSiteWithdrawal(
  id: number,
  reason: string,
  attempt: number,
  reference = '',
  proofToken = ''
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/site-withdrawals/${id}/recall`,
    { reason, attempt_number: attempt, tx_id: reference },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function markSiteWithdrawalPaid(
  id: number,
  body: { tx_id: string; proof: string; attempt_number: number },
  proofToken: string
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/site-withdrawals/${id}/paid`,
    body,
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function rejectSiteWithdrawal(
  id: number,
  reason: string,
  proofToken: string
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/site-withdrawals/${id}/reject`,
    { reason },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function getAdminSiteBonusMarginFill(
  siteId: number
): Promise<{ site_id: number; enabled: boolean }> {
  const res = await api.get<ApiResponse<{ site_id: number; enabled: boolean }>>(
    `${BASE}/sites/${siteId}/bonus-margin-fill`
  )
  return requireServerSuccess(res.data).data
}

export async function saveAdminSiteBonusMarginFill(
  siteId: number,
  enabled: boolean,
  proofToken: string
): Promise<void> {
  const res = await api.put<ApiResponse<unknown>>(
    `${BASE}/sites/${siteId}/bonus-margin-fill`,
    { enabled },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function runHourlySettlementNow(
  proofToken: string
): Promise<HourlySettlementRunResult> {
  const res = await api.post<ApiResponse<HourlySettlementRunResult>>(
    `${BASE}/hourly-settlement/run`,
    undefined,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}
