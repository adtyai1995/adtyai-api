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
import { api, securityProofConfig, type ApiResponse } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

// Ported from the previous fork and reduced to USD: no CNY conversion and no
// subscription orders (adty task 3.5).

export type UnifiedOrderType =
  | 'topup'
  | 'consumption'
  | 'voucher'
  | 'withdrawal'
  | 'commission'
  | 'staff_adjustment'
  | 'other'

export type PageResponse<T> = {
  page: number
  page_size: number
  total: number
  items: T[]
}

export type RechargeAuditOrder = {
  id: number
  user_id: number
  username: string
  site_id: number | null
  site_name: string
  order_type: UnifiedOrderType
  source_type?: string
  reference?: string
  original_trade_no?: string
  team_id?: number
  business?: 'wallet_topup' | 'team_topup' | 'owner_margin_topup'
  trade_no: string
  payment_method: string
  payment_provider: string
  payment_scene?: string
  payment_scene_name?: string
  payment_scene_version?: number
  status: string
  create_time: number
  complete_time: number
  amount: number
  money: number
  has_ext: boolean
  face_usd: string
  bonus_usd: string
  credit_quota: number
  pay_amount: string
  pay_currency: string
  paid_amount: string
  paid_currency: string
  paid_tx_hash: string
  paid_source: string
  channel_id: number
  channel_name: string
  /** Epay button name at order time, for example Alipay 1. */
  method_label?: string
  anomaly: '' | 'missing_ext' | 'paid_mismatch'
  actions: { complete: boolean; query: boolean }
}

export type RechargeAuditSummary = {
  orders: number
  credited_usd: string
  bonus_usd: string
  currency: 'USD'
  status_options: string[]
  provider_option: string[]
  site_options: { site_id: number; site_name: string }[]
  provider_capabilities: {
    provider: string
    label: string
    query: boolean
    complete: boolean
  }[]
}

export type PaymentOrphanEvent = {
  id: number
  provider: string
  event_type: string
  reference_id: string
  status: string
  reason: string
  error: string
  create_time: number
  resolution_note: string
  can_credit: boolean
  review?: PaymentOrphanReview
}

type PaymentOrphanReviewStatus =
  | 'pending_review'
  | 'refunded'
  | 'never_credited'
  | 'dismissed'

export type PaymentOrphanDismissalReason =
  | 'not_this_order'
  | 'reversal_canceled'

export type PaymentOrphanReview = {
  id: number
  status: PaymentOrphanReviewStatus
  note: string
  proof: string
  dismissal_reason?: PaymentOrphanDismissalReason
  trade_no: string
  external_amount: string
  external_currency: string
  created_at: number
  operator_id: number
  operator_username?: string
}

export type PaymentOrphanReviewRequest = {
  status: PaymentOrphanReviewStatus
  trade_no: string
  external_amount: string
  external_currency: string
  proof: string
  note: string
  dismissal_reason?: PaymentOrphanDismissalReason
}

export type RechargeAuditFilters = {
  keyword?: string
  status?: string
  provider?: string
  method?: string
  site_id?: number
  order_type?: UnifiedOrderType
  page: number
  pageSize: number
}

function auditParams(filters: RechargeAuditFilters) {
  return {
    keyword: filters.keyword || undefined,
    status: filters.status || undefined,
    provider: filters.provider || undefined,
    method: filters.method || undefined,
    site_id: filters.site_id,
    order_type: filters.order_type || undefined,
    p: filters.page,
    page_size: filters.pageSize,
  }
}

export async function getRechargeAudit(
  filters: RechargeAuditFilters,
  ownerMode = false,
  archivedSiteId?: number
) {
  const res = await api.get<ApiResponse<PageResponse<RechargeAuditOrder>>>(
    ownerMode
      ? '/api/adty/site/orders'
      : '/api/user/admin/finance/recharge-audit',
    { params: { ...auditParams(filters), archived_site_id: archivedSiteId } }
  )
  return requireServerSuccess(res.data).data
}

export async function getRechargeAuditSummary(
  filters: RechargeAuditFilters,
  ownerMode = false
) {
  const res = await api.get<ApiResponse<RechargeAuditSummary>>(
    ownerMode
      ? '/api/adty/site/orders/summary'
      : '/api/user/admin/finance/recharge-audit/summary',
    { params: auditParams(filters) }
  )
  return requireServerSuccess(res.data).data
}

export type OrderTraceSection =
  | 'business'
  | 'funds'
  | 'payments'
  | 'wallet'
  | 'commissions'
  | 'commission_movements'
  | 'site_wallet'
  | 'exceptions'
  | 'reviews'

export type OrderTraceEntry = {
  id: number
  kind: string
  source: string
  status: string
  created_at: number
  reference: string
  proof?: string
  amount?: string
  currency?: string
  delta_quota?: number
  balance_before?: string
  balance_after?: string
  pending_delta?: string
  available_delta?: string
  frozen_delta?: string
  withdrawn_delta?: string
  operator_id?: number
  operator_username?: string
  note?: string
}

export type OrderTrace = PageResponse<OrderTraceEntry> & {
  cancellation?: {
    can_cancel: boolean
    cancel_deadline: number
    cancel_reason: string
  } | null
  order: RechargeAuditOrder
  section: OrderTraceSection
  sections: OrderTraceSection[]
}

export async function getOrderTrace(
  tradeNo: string,
  section: OrderTraceSection,
  page: number,
  ownerMode = false,
  orderType?: UnifiedOrderType,
  sourceType?: string,
  archivedSiteId?: number
) {
  const prefix = ownerMode
    ? '/api/adty/site/orders'
    : '/api/user/admin/finance/recharge-audit'
  const res = await api.get<ApiResponse<OrderTrace>>(
    `${prefix}/${encodeURIComponent(tradeNo)}`,
    {
      params: {
        section,
        p: page,
        page_size: 20,
        order_type: orderType,
        source_type: sourceType,
        archived_site_id: archivedSiteId,
      },
    }
  )
  return requireServerSuccess(res.data).data
}

export async function getPaymentOrphans(status: string, page: number) {
  const res = await api.get<ApiResponse<PageResponse<PaymentOrphanEvent>>>(
    '/api/user/admin/finance/payment-orphans',
    { params: { status, p: page, page_size: 20 } }
  )
  return requireServerSuccess(res.data).data
}

export async function creditPaymentOrphan(
  id: number,
  note: string,
  proofToken: string
) {
  const res = await api.post<ApiResponse<null>>(
    `/api/user/admin/finance/payment-orphans/${id}/credit`,
    { note },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function resolvePaymentOrphan(
  id: number,
  review: PaymentOrphanReviewRequest,
  proofToken: string
) {
  const res = await api.post<ApiResponse<PaymentOrphanReview>>(
    `/api/user/admin/finance/payment-orphans/${id}/resolve`,
    review,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}

/** A historical task earning whose original charge is missing (needs_review). */
export type SiteEarningReview = {
  operation_key: string
  root_operation_key: string
  site_id: number
  site_owner_user_id: number
  user_id: number
  quota: number
  markup: number
  cost_factor: number
  risk_flag: string
  review_status: string
  day: string
  created_at: number
}

export type SiteEarningDecision = 'released' | 'skipped'

export async function getSiteEarningReviews(page: number, pageSize: number) {
  const res = await api.get<
    ApiResponse<{ total: number; items: SiteEarningReview[] }>
  >('/api/user/admin/finance/site-earning-reviews', {
    params: { p: page, page_size: pageSize },
  })
  return requireServerSuccess(res.data).data
}

export async function resolveSiteEarningReview(
  body: {
    operation_key: string
    original_charge: SiteEarningDecision
    reason: string
  },
  proofToken: string
) {
  const res = await api.post<ApiResponse<unknown>>(
    '/api/user/admin/finance/site-earning-reviews/resolve',
    body,
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

type GiftFulfillmentStatus =
  | 'pending_review'
  | 'pending'
  | 'fulfilled'
  | 'canceled'

export type GiftFulfillment = {
  id: number
  trade_no: string
  user_id: number
  username?: string
  site_id: number
  bonus_usd: string
  bonus_quota: number
  original_source: string
  original_earning: string
  original_margin: string
  status: GiftFulfillmentStatus | string
  reason: string
  created_at: number
  updated_at: number
}

export async function getAdminGiftFulfillments(
  status: string,
  page: number,
  pageSize = 20
) {
  const res = await api.get<ApiResponse<PageResponse<GiftFulfillment>>>(
    '/api/adty/admin/gift-fulfillments',
    { params: { status: status || undefined, p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data
}

export async function reviewAdminGiftFulfillment(
  id: number,
  body: { action: 'approve' | 'reject'; note: string },
  proofToken?: string
) {
  const res = await api.post<
    ApiResponse<{ item: GiftFulfillment; fulfilled: boolean }>
  >(
    `/api/adty/admin/gift-fulfillments/${id}/review`,
    body,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function completeTopupManually(
  tradeNo: string,
  proof: string,
  note: string,
  proofToken: string
) {
  const res = await api.post<ApiResponse<{ already_done: boolean }>>(
    `/api/adty/admin/topup/${encodeURIComponent(tradeNo)}/complete`,
    { proof, note },
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}

export async function queryTopupPayment(tradeNo: string, proofToken: string) {
  const res = await api.post<ApiResponse<{ status: string }>>(
    `/api/adty/admin/topup/${encodeURIComponent(tradeNo)}/query`,
    undefined,
    securityProofConfig(proofToken)
  )
  return requireServerSuccess(res.data).data
}
