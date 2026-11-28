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

import type {
  SiteWallet,
  SiteWalletLedgerPage,
} from '@/features/adty-ledger/site-wallet-labels'
import type {
  SettlementPage,
  SettlementSheet,
} from '@/features/adty-site-shared/settlement-types'
import { api } from '@/lib/api'
import { createIdempotencyKey } from '@/lib/idempotency'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { OwnerEarnings } from '../types'
import {
  archivedQuery,
  BASE,
  OWNER_PAGE_SIZE,
  type ApiResponse,
} from './shared'

type SiteWithdrawRules = {
  configured: boolean
  min_usd?: string
  fee_usd?: string
  usdt_usd_rate?: string
  methods: string[]
}

export type SiteWithdrawal = {
  attempt_open?: boolean
  id: number
  amount_usd: string
  fee_usd: string
  method: string
  network: string
  account_no?: string
  account_name?: string
  qr_image_url?: string
  status: string
  rate: string
  payout_amount: string
  payout_currency: string
  created_at?: number
}

export async function getSiteWithdrawRules(
  siteId?: number
): Promise<SiteWithdrawRules> {
  const res = await api.get<ApiResponse<SiteWithdrawRules>>(
    `${BASE}/withdrawals/rules`,
    { params: archivedQuery(siteId) }
  )
  return requireServerSuccess(res.data).data
}

export async function getSiteWithdrawalQuote(
  amount: string,
  method: string,
  siteId?: number
) {
  const res = await api.get<ApiResponse<{ payout_amount: string }>>(
    `${BASE}/withdrawals/rules`,
    { params: { ...archivedQuery(siteId), amount_usd: amount, method } }
  )
  return requireServerSuccess(res.data).data.payout_amount
}

export async function getSiteWithdrawals(
  siteId?: number,
  page = 1,
  status = '',
  number = ''
) {
  const res = await api.get<
    ApiResponse<{ items: SiteWithdrawal[]; total: number }>
  >(`${BASE}/withdrawals`, {
    params: {
      ...archivedQuery(siteId),
      p: page,
      page_size: OWNER_PAGE_SIZE,
      status,
      number,
    },
  })
  return requireServerSuccess(res.data).data
}

/** Uploads an Alipay payout QR or payout proof image (PNG, JPEG or WebP, up to 5 MB) and returns a signed URL. */
export async function uploadOwnerWithdrawalQR(
  file: File,
  purpose?: 'withdrawal_qr' | 'payment_proof'
): Promise<string> {
  const form = new FormData()
  form.append('file', file)
  if (purpose) {
    form.append('purpose', purpose)
  }
  const res = await api.post<ApiResponse<{ url: string }>>(
    `${BASE}/withdrawals/qr`,
    form
  )
  return requireServerSuccess(res.data).data.url
}

export async function createSiteWithdrawal(
  body: {
    site_id: number
    amount_usd: string
    method: string
    network: string
    account_no: string
    account_name: string
    qr_image_url?: string
    expected_payout?: string
    expected_rate: string
    idempotencyKey: string
  },
  siteId?: number,
  proof?: string
): Promise<SiteWithdrawal> {
  const res = await api.post<ApiResponse<SiteWithdrawal>>(
    `${BASE}/withdrawals`,
    {
      site_id: body.site_id,
      amount_usd: body.amount_usd,
      method: body.method,
      network: body.network,
      account_no: body.account_no,
      account_name: body.account_name,
      qr_image_url: body.qr_image_url ?? '',
      expected_rate: body.expected_rate,
      expected_payout: body.expected_payout,
    },
    {
      params: archivedQuery(siteId),
      headers: {
        'Idempotency-Key': body.idempotencyKey,
        ...(proof ? { 'X-Security-Proof': proof } : {}),
      },
      ...(proof ? { singleUseAuthorization: true } : {}),
    }
  )
  return requireServerSuccess(res.data).data
}

export async function transferEarningToMargin(
  amountUsd: string,
  idempotencyKey: string = createIdempotencyKey()
): Promise<void> {
  const res = await api.post<ApiResponse<{ transferred: boolean }>>(
    `${BASE}/wallets/earning-to-margin`,
    { amount_usd: amountUsd },
    { headers: { 'Idempotency-Key': idempotencyKey } }
  )
  requireServerSuccess(res.data)
}

/** Earnings and margin wallets; the server never returns the operating wallet here. */
export async function getOwnerWallets(): Promise<SiteWallet[]> {
  const res = await api.get<ApiResponse<SiteWallet[]>>(`${BASE}/wallets`)
  const data = requireServerSuccess(res.data).data
  return Array.isArray(data) ? data : []
}

export async function getOwnerWalletLedger(
  kind: string,
  page: number,
  pageSize: number
): Promise<SiteWalletLedgerPage> {
  const res = await api.get<ApiResponse<SiteWalletLedgerPage>>(
    `${BASE}/wallet-ledgers`,
    { params: { kind: kind || undefined, p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data
}

export async function cancelSiteWithdrawal(
  id: number,
  siteId?: number
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/withdrawals/${id}/cancel`,
    undefined,
    { params: archivedQuery(siteId) }
  )
  requireServerSuccess(res.data)
}

export type SiteInviteCommissionWithdrawal = {
  site_id?: number
  id: number
  user_id: number
  username?: string
  created_at?: number
  legacy_decision_by?: number
  legacy_decision_at?: number
  reviewed_by?: number
  reviewed_at?: number
  paid_by?: number
  paid_at?: number
  failure_by?: number
  failure_at?: number
  can_cancel: boolean
  cancel_deadline: number
  cancel_reason: string
  amount_usd: string
  fee_usd: string
  net_usd: string
  method: string
  network: string
  account_no: string
  account_name: string
  qr_image_url: string
  status: string
  payout_amount: string
  payout_currency: string
  tx_id: string
  proof_note: string
  reject_reason: string
}

function commissionPath(closed: boolean) {
  return closed
    ? '/api/user/admin/referral/closed-site-withdrawals'
    : `${BASE}/commission-withdrawals`
}

export async function getOwnerCommissionWithdrawals(
  page: number,
  status: string,
  closed = false
) {
  const res = await api.get<
    ApiResponse<{ items: SiteInviteCommissionWithdrawal[]; total: number }>
  >(`${commissionPath(closed)}`, {
    params: { p: page, page_size: OWNER_PAGE_SIZE, status },
  })
  return requireServerSuccess(res.data).data
}

export async function reviewOwnerCommissionWithdrawal(
  id: number,
  approve: boolean,
  reason: string,
  closed = false,
  failedPayout = false
): Promise<void> {
  const res = await api.post<ApiResponse<{ reviewed: boolean }>>(
    `${commissionPath(closed)}/${id}/${failedPayout ? 'failed' : 'review'}`,
    { approve, reason }
  )
  requireServerSuccess(res.data)
}

export async function markOwnerCommissionWithdrawalPaid(
  id: number,
  txId: string,
  proof: string,
  closed = false
): Promise<void> {
  const res = await api.post<ApiResponse<{ paid: boolean }>>(
    `${commissionPath(closed)}/${id}/paid`,
    { tx_id: txId, proof }
  )
  requireServerSuccess(res.data)
}

export type OwnerEarningLine = {
  id: number
  user_id?: number
  username?: string
  model_name: string
  group: string
  request_id: string
  revenue_usd?: string
  platform_usd?: string
  markup?: string
  earning_usd: string
  created_at: number
}

export async function getOwnerEarningLines(
  page = 1,
  pageSize = OWNER_PAGE_SIZE
): Promise<OwnerEarningLine[]> {
  const res = await api.get<ApiResponse<OwnerEarningLine[]>>(
    `${BASE}/earnings/lines`,
    { params: { p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data ?? []
}

export type RedeemedOwnerVoucher = {
  trade_no: string
  purpose: string
  amount_usd: string
  quota: number
  replayed?: boolean
}

/** Redeems a platform-issued margin recharge code into the site's margin wallet. */
export async function redeemOwnerMarginVoucher(
  code: string
): Promise<RedeemedOwnerVoucher> {
  const res = await api.post<ApiResponse<RedeemedOwnerVoucher>>(
    '/api/adty/site/margin/vouchers/redeem',
    { code: code.trim() }
  )
  return requireServerSuccess(res.data).data
}

export type { SettlementPage, SettlementSheet }

export async function getOwnerSettlementSheets(
  p: number,
  day: string,
  siteId?: number
): Promise<SettlementPage> {
  const res = await api.get<ApiResponse<SettlementPage>>(
    `${BASE}/settlement-sheets`,
    {
      params: {
        p,
        page_size: 20,
        business_day: day || undefined,
        ...archivedQuery(siteId),
      },
    }
  )
  return requireServerSuccess(res.data).data ?? { items: [], total: 0 }
}

export async function getOwnerSettlementDetail(
  id: number,
  siteId?: number
): Promise<SettlementSheet> {
  const res = await api.get<ApiResponse<SettlementSheet>>(
    `${BASE}/settlement-sheets`,
    { params: { sheet_id: id, ...archivedQuery(siteId) } }
  )
  const sheet = requireServerSuccess(res.data).data
  if (!sheet) throw new Error(i18next.t('Settlement sheet is missing'))
  return sheet
}

export async function getOwnerEarnings(
  p: number,
  kind: string,
  siteId?: number
): Promise<OwnerEarnings> {
  const res = await api.get<ApiResponse<OwnerEarnings>>(`${BASE}/earnings`, {
    params: {
      ...archivedQuery(siteId),
      p,
      page_size: OWNER_PAGE_SIZE,
      kind: kind || undefined,
    },
  })
  return requireServerSuccess(res.data).data
}
