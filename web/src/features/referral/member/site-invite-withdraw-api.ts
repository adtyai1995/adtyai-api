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
import type { TFunction } from 'i18next'

import { api } from '@/lib/api'
import {
  maxBigInt,
  parseUsdUnits,
  parseUsdUnitsOrZero,
  USD_SCALE_FACTOR,
} from '@/lib/money-bigint'
import { requireServerSuccess } from '@/lib/server-error-message'
import {
  WITHDRAWAL_STATUS_LABELS,
  WITHDRAWAL_TARGET_LABELS,
} from '@/lib/withdrawal-shared'
import { FIXED_QUOTA_PER_UNIT } from '@/stores/system-config-store'

import type { SiteCommission } from './site-commission-panel'

export type SiteInviteWithdrawRules = {
  configured: boolean
  min_usd?: string
  usdt_network_fees?: Record<string, string>
  fee_usd?: string
  cny_rate?: string
  methods: string[]
  usdt_networks?: string[]
}

export type SiteInviteWithdrawal = {
  site_id?: number
  id: number
  amount_usd: string
  fee_usd: string
  net_usd: string
  method: string
  network: string
  account_no: string
  account_name: string
  status: string
  can_cancel: boolean
  cancel_deadline: number
  cancel_reason: string
  payout_amount: string
  payout_currency: string
  tx_id?: string
  proof_note?: string
  reject_reason: string
}

export type SiteInviteWithdrawQuote = {
  network?: string
  quote_id: string
  rate: string
  fee_usd: string
  payout_amount: string
  payout_currency: string
}

type ApiResponse<T> = {
  success: boolean
  message?: string
  code?: string
  data: T
}

export const SITE_INVITE_METHODS = ['balance', 'usdt', 'alipay'] as const
export type SiteInviteMethod = (typeof SITE_INVITE_METHODS)[number]

/** Match the server's exact decimal comparisons: trailing zeros do not change the amount. */
export function siteInviteAmountError(
  t: TFunction,
  amount: bigint | null,
  method: SiteInviteMethod,
  available: bigint
): string {
  if (amount === null || amount <= 0n) return t('Enter a withdrawal amount')
  if (method === 'usdt' && amount % (USD_SCALE_FACTOR / 1_000_000n) !== 0n) {
    return t('Amount can have at most 6 decimal places')
  }
  if (method === 'alipay' && amount % (USD_SCALE_FACTOR / 100n) !== 0n) {
    return t('Amount can have at most 2 decimal places')
  }
  if (
    method === 'balance' &&
    (amount * BigInt(FIXED_QUOTA_PER_UNIT)) % USD_SCALE_FACTOR !== 0n
  ) {
    return t(
      'Enter a USD amount that converts to whole quota units (multiples of $0.000002).'
    )
  }
  if (amount > available) return t('Not enough withdrawable commission')
  return ''
}

export async function loadSiteInviteWithdrawRules(
  siteId: number
): Promise<SiteInviteWithdrawRules> {
  const res = await api.get<ApiResponse<SiteInviteWithdrawRules>>(
    '/api/adty/site-commissions/withdrawals/rules',
    { params: { site_id: siteId } }
  )
  return requireServerSuccess(res.data).data
}

export async function loadSiteInviteWithdrawals(): Promise<
  SiteInviteWithdrawal[]
> {
  const res = await api.get<ApiResponse<{ items?: SiteInviteWithdrawal[] }>>(
    '/api/adty/site-commissions/withdrawals'
  )
  return requireServerSuccess(res.data).data.items ?? []
}

export async function fetchSiteInviteWithdrawQuote(
  siteId: number,
  amountUsd: string,
  method: SiteInviteMethod,
  network: string
): Promise<SiteInviteWithdrawQuote> {
  const res = await api.get<ApiResponse<SiteInviteWithdrawQuote>>(
    '/api/adty/site-commissions/withdrawals/quote',
    {
      params: {
        site_id: siteId,
        amount_usd: amountUsd,
        method,
        network: method === 'usdt' ? network : undefined,
      },
    }
  )
  if (res.data.success === false && res.data.code === 'quote_changed') {
    return res.data.data
  }
  return requireServerSuccess(res.data).data
}

export async function createSiteInviteWithdrawal(body: {
  siteId: number
  amount: string
  method: SiteInviteMethod
  network: string
  accountNo: string
  accountName: string
  qrUrl: string
  expectedQuoteId: string
  idempotencyKey: string
}): Promise<
  { kind: 'ok' } | { kind: 'quote_changed'; quote: SiteInviteWithdrawQuote }
> {
  const res = await api.post<ApiResponse<SiteInviteWithdrawQuote>>(
    '/api/adty/site-commissions/withdrawals',
    {
      amount_usd: body.amount,
      site_id: body.siteId,
      method: body.method,
      network: body.method === 'usdt' ? body.network : '',
      account_no:
        body.method === 'usdt' || body.method === 'alipay'
          ? body.accountNo
          : '',
      account_name: body.method === 'alipay' ? body.accountName : '',
      qr_image_url: body.method === 'alipay' ? body.qrUrl : '',
      expected_quote_id: body.expectedQuoteId,
    },
    { headers: { 'Idempotency-Key': body.idempotencyKey } }
  )
  if (res.data.success === false && res.data.code === 'quote_changed') {
    return { kind: 'quote_changed', quote: res.data.data }
  }
  requireServerSuccess(res.data)
  return { kind: 'ok' }
}

export async function cancelSiteInviteWithdrawal(id: number): Promise<void> {
  const res = await api.post<ApiResponse<{ canceled: boolean }>>(
    `/api/adty/site-commissions/withdrawals/${id}/cancel`
  )
  requireServerSuccess(res.data)
}

export function freeCommissionAmountUnits(
  row: SiteCommission,
  nowSeconds: number
): bigint {
  if (
    row.status !== 'available' ||
    !row.available_at ||
    row.available_at > nowSeconds
  ) {
    return 0n
  }
  const explicitWithdrawable = parseUsdUnits(row.withdrawable_usd, {
    overflow: 'truncate',
  })
  if (explicitWithdrawable !== null) {
    return maxBigInt(0n, explicitWithdrawable)
  }
  const amount = parseUsdUnitsOrZero(row.amount_usd)
  const converted = parseUsdUnitsOrZero(row.converted_usd)
  const withdrawn = parseUsdUnitsOrZero(row.withdrawn_usd)
  const pendingWithdrawal = parseUsdUnitsOrZero(
    row.pending_withdrawal_usd ?? row.frozen_usd
  )
  const clawed = parseUsdUnitsOrZero(row.clawed_usd)
  return maxBigInt(
    0n,
    amount - converted - withdrawn - pendingWithdrawal - clawed
  )
}

export function frozenPendingCommissionAmountUnits(
  row: SiteCommission,
  nowSeconds: number
): bigint {
  const isFrozenPeriod =
    row.status === 'covered' ||
    (row.status === 'available' &&
      row.available_at > 0 &&
      row.available_at > nowSeconds)
  if (!isFrozenPeriod) {
    return 0n
  }
  const amount = parseUsdUnitsOrZero(row.amount_usd)
  const converted = parseUsdUnitsOrZero(row.converted_usd)
  const withdrawn = parseUsdUnitsOrZero(row.withdrawn_usd)
  const pendingWithdrawal = parseUsdUnitsOrZero(
    row.pending_withdrawal_usd ?? row.frozen_usd
  )
  const clawed = parseUsdUnitsOrZero(row.clawed_usd)
  return maxBigInt(
    0n,
    amount - converted - withdrawn - pendingWithdrawal - clawed
  )
}

export function siteInviteMethodLabel(method: string): string {
  if (method in WITHDRAWAL_TARGET_LABELS) {
    return WITHDRAWAL_TARGET_LABELS[
      method as keyof typeof WITHDRAWAL_TARGET_LABELS
    ]
  }
  return method
}

export function siteInviteStatusLabel(status: string): string {
  if (status in WITHDRAWAL_STATUS_LABELS) {
    return WITHDRAWAL_STATUS_LABELS[
      status as keyof typeof WITHDRAWAL_STATUS_LABELS
    ]
  }
  return status
}
