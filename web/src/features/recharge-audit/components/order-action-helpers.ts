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

import { isPositiveDecimalUsd } from '@/features/adty-site-shared/money-bigint'

import {
  getOrderTrace,
  type ManualRefundRecord,
  type OrderTrace,
  type OrderTraceEntry,
  type RechargeAuditOrder,
  type RefundPageFacts,
} from '../api'

export type OrderActionProps = {
  order: RechargeAuditOrder | null
  onOpenChange: (open: boolean) => void
  onDone: () => void
}

export type ManualRefundStep =
  | 'approve'
  | 'reclaim'
  | 'bonus'
  | 'commission'
  | 'payout'
  | 'complete'
  | 'terminate'

export function isExternalReversalTraceEntry(entry: OrderTraceEntry): boolean {
  const eventId = (entry.reference ?? '').trim().toLowerCase()
  if (eventId.startsWith('reversal:')) return true
  const eventType = (entry.source ?? '').trim().toLowerCase()
  return (
    eventType.includes('refund') ||
    eventType.includes('chargeback') ||
    eventType.includes('dispute') ||
    eventType.includes('reversal')
  )
}

export function isPositiveAmount(value?: string): boolean {
  return isPositiveDecimalUsd(value)
}

export async function fetchAllOrderExceptionTraces(
  tradeNo: string
): Promise<OrderTrace> {
  const first = await getOrderTrace(tradeNo, 'exceptions', 1, false)
  const items: OrderTraceEntry[] = [...(first.items ?? [])]
  const pageSize = first.page_size > 0 ? first.page_size : 20
  const maxPages = 50
  const totalPages = Math.min(
    maxPages,
    Math.max(1, Math.ceil((first.total ?? items.length) / pageSize))
  )
  if (totalPages > 1) {
    const seen = new Set(items.map((item) => item.id))
    for (let page = 2; page <= totalPages; page += 1) {
      const next = await getOrderTrace(tradeNo, 'exceptions', page, false)
      const pageItems = next.items ?? []
      if (pageItems.length === 0) break
      for (const entry of pageItems) {
        if (!seen.has(entry.id)) {
          seen.add(entry.id)
          items.push(entry)
        }
      }
    }
  }
  return { ...first, items }
}

export function resolveTerminationCopy(params: {
  ownerMode?: boolean
  order: RechargeAuditOrder | null
  facts: RefundPageFacts | undefined
  selected: ManualRefundRecord | undefined
  t: TFunction
}): { terminationDescription: string; terminationResult: string } {
  const { ownerMode, order, facts, selected, t } = params
  const teamRefund = Boolean(facts?.team_id ?? order?.team_id)
  const ownerRefund = order?.business === 'owner_self_use_topup'
  const release = selected && facts?.team_releases?.[selected.refund_id]
  const releaseReview =
    selected && facts?.team_release_reviews?.[selected.refund_id]

  let terminationDescription = ownerMode
    ? t(
        'Terminating releases the refund occupancy and restores any reclaimed customer principal.'
      )
    : t(
        'Terminating releases the refund occupancy and restores any reclaimed customer principal and subsite operating wallet balance.'
      )
  let terminationResult = ownerMode
    ? t(
        'This refund was terminated. Any reclaimed customer principal has been restored.'
      )
    : t(
        'This refund was terminated. Any reclaimed customer principal and subsite operating wallet balance has been restored.'
      )

  if (teamRefund) {
    terminationDescription = t(
      'Termination returns deducted principal to the original team and recharge lot.'
    )
    terminationResult = t('No team principal was deducted.')
    if (
      releaseReview ||
      (selected?.deducted_principal_quota && (!release || !facts?.team_lot_id))
    ) {
      terminationResult = t(
        'This team recharge requires historical principal review'
      )
    } else if (release) {
      terminationResult = t(
        'Returned {{amount}} USD to team {{team}}, lot {{lot}}, ledger {{ledger}}.',
        {
          amount: release.amount_usd,
          team: facts?.team_id,
          lot: facts?.team_lot_id,
          ledger: release.ledger_id,
        }
      )
    }
  } else if (ownerRefund) {
    terminationDescription = t(
      'Termination releases the owner refund reservation.'
    )
    terminationResult = t('Owner refund reservation released.')
  }

  return { terminationDescription, terminationResult }
}

export function buildManualRefundStepPayload(params: {
  tradeNo: string | undefined
  refundId: string
  step: ManualRefundStep
  stepIdempotencyKey?: string
  payoutIdempotencyKey: string
  payoutStatus: string
  payoutCurrency: string
  payoutAmount: string
  payoutVoucher: string
  payoutAt: string
  terminateNote: string
}): { body: Record<string, unknown>; context: Record<string, unknown> } {
  const {
    tradeNo,
    refundId,
    step,
    stepIdempotencyKey,
    payoutIdempotencyKey,
    payoutStatus,
    payoutCurrency,
    payoutAmount,
    payoutVoucher,
    payoutAt,
    terminateNote,
  } = params
  const body: Record<string, unknown> = {
    idempotency_key:
      step === 'payout'
        ? payoutIdempotencyKey || `${refundId}:payout`
        : stepIdempotencyKey || `${refundId}:${step}`,
  }
  const trimmedPayoutAt = payoutAt.trim()
  const parsedPayoutMs = trimmedPayoutAt
    ? new Date(trimmedPayoutAt).getTime()
    : Number.NaN
  const paidAtTimestamp = Number.isFinite(parsedPayoutMs)
    ? Math.floor(parsedPayoutMs / 1000)
    : 0
  if (step === 'payout') {
    body.status = payoutStatus
    body.currency = payoutCurrency.trim()
    body.amount = payoutAmount.trim()
    body.voucher = payoutVoucher.trim()
    body.paid_at = paidAtTimestamp
  }
  // The proof binds the note, so the body and the proof context carry the same text.
  const note = step === 'terminate' ? terminateNote.trim() : ''
  if (note) body.note = note

  const context: Record<string, unknown> = {
    trade_no: tradeNo,
    refund_id: refundId,
    step,
    note: note || undefined,
    payout_status: step === 'payout' ? payoutStatus : undefined,
    payout_currency: step === 'payout' ? payoutCurrency.trim() : undefined,
    payout_amount: step === 'payout' ? payoutAmount.trim() : undefined,
    payout_voucher: step === 'payout' ? payoutVoucher.trim() : undefined,
    payout_at:
      step === 'payout' && Number.isFinite(parsedPayoutMs)
        ? paidAtTimestamp
        : undefined,
  }
  return { body, context }
}
