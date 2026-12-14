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
  SettlementPage,
  SettlementSheet,
} from '@/features/reseller/shared/settlement-types'
import type {
  SiteWallet,
  SiteWalletLedgerPage,
} from '@/features/reseller/shared/site-wallet-labels'
import { api, securityProofConfig } from '@/lib/api'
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
  networks: string[]
  usdt_network_fees: Record<string, string>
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
  network: string,
  siteId?: number
) {
  const res = await api.get<
    ApiResponse<{
      network: string
      fee_usd: string
      payout_amount: string
      final?: boolean
      platform_supplement_usd?: string
    }>
  >(`${BASE}/withdrawals/rules`, {
    params: { ...archivedQuery(siteId), amount_usd: amount, method, network },
  })
  return requireServerSuccess(res.data).data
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

export async function createSiteWithdrawal(
  body: {
    site_id: number
    amount_usd: string
    method: string
    network: string
    account_no: string
    account_name: string
    qr_image_url?: string
    expected_fee: string
    expected_payout: string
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
      expected_fee: body.expected_fee,
      expected_payout: body.expected_payout,
    },
    {
      params: archivedQuery(siteId),
      ...(proof ? securityProofConfig(proof) : {}),
      headers: {
        'Idempotency-Key': body.idempotencyKey,
        ...(proof ? securityProofConfig(proof).headers : {}),
      },
    }
  )
  return requireServerSuccess(res.data).data
}

export async function transferEarningToMargin(
  amountUsd: string,
  idempotencyKey: string = createIdempotencyKey(),
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ transferred: boolean }>>(
    `${BASE}/wallets/earning-to-margin`,
    { amount_usd: amountUsd },
    {
      headers: {
        'Idempotency-Key': idempotencyKey,
        ...(proofToken ? securityProofConfig(proofToken).headers : {}),
      },
    }
  )
  requireServerSuccess(res.data)
}

/** Earnings and margin wallets; the server never returns the operating wallet here. */
export async function getOwnerWallets(): Promise<SiteWallet[]> {
  const res = await api.get<ApiResponse<SiteWallet[]>>(`${BASE}/wallets`)
  const data = requireServerSuccess(res.data).data
  return Array.isArray(data) ? data : []
}

export async function getArchivedOwnerWallets(
  siteId: number
): Promise<SiteWallet[]> {
  const res = await api.get<ApiResponse<SiteWallet[]>>(`${BASE}/wallets`, {
    params: archivedQuery(siteId),
  })
  const data = requireServerSuccess(res.data).data
  return Array.isArray(data) ? data : []
}

export async function getSiteMarginRefunds(
  siteId?: number,
  page = 1,
  status = ''
) {
  const res = await api.get<
    ApiResponse<{ items: SiteWithdrawal[]; total: number }>
  >(`${BASE}/margin-refunds`, {
    params: {
      ...archivedQuery(siteId),
      p: page,
      page_size: OWNER_PAGE_SIZE,
      status,
    },
  })
  return requireServerSuccess(res.data).data
}

export async function createSiteMarginRefund(
  body: {
    site_id: number
    amount_usd: string
    method: string
    network: string
    account_no: string
    expected_fee: string
    expected_payout: string
    idempotencyKey: string
  },
  siteId?: number,
  proof?: string
): Promise<SiteWithdrawal> {
  const res = await api.post<ApiResponse<SiteWithdrawal>>(
    `${BASE}/margin-refunds`,
    {
      site_id: body.site_id,
      amount_usd: body.amount_usd,
      method: body.method,
      network: body.network,
      account_no: body.account_no,
      expected_fee: body.expected_fee,
      expected_payout: body.expected_payout,
    },
    {
      params: archivedQuery(siteId),
      ...(proof ? securityProofConfig(proof) : {}),
      headers: {
        'Idempotency-Key': body.idempotencyKey,
        ...(proof ? securityProofConfig(proof).headers : {}),
      },
    }
  )
  return requireServerSuccess(res.data).data
}

export async function cancelSiteMarginRefund(
  id: number,
  siteId?: number
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(
    `${BASE}/margin-refunds/${id}/cancel`,
    undefined,
    { params: archivedQuery(siteId) }
  )
  requireServerSuccess(res.data)
}

export async function getOwnerWalletLedger(
  kind: string,
  page: number,
  pageSize: number,
  siteId?: number
): Promise<SiteWalletLedgerPage> {
  const res = await api.get<ApiResponse<SiteWalletLedgerPage>>(
    `${BASE}/wallet-ledgers`,
    {
      params: {
        ...archivedQuery(siteId),
        kind: kind || undefined,
        p: page,
        page_size: pageSize,
      },
    }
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

export type OwnerEarningLinesPage = {
  items: OwnerEarningLine[]
  total: number
  groups: string[]
}

export async function getOwnerEarningLines(
  page = 1,
  pageSize = OWNER_PAGE_SIZE,
  filters: { search?: string; group?: string; siteId?: number } = {}
): Promise<OwnerEarningLinesPage> {
  const res = await api.get<
    ApiResponse<OwnerEarningLine[]> & { total: number; groups: string[] }
  >(`${BASE}/earnings/lines`, {
    params: {
      ...archivedQuery(filters.siteId),
      p: page,
      page_size: pageSize,
      search: filters.search?.trim() || undefined,
      group: filters.group || undefined,
    },
  })
  const response = requireServerSuccess(res.data)
  return {
    items: response.data ?? [],
    total: response.total,
    groups: response.groups,
  }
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
