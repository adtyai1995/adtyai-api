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
import {
  formatUsdUnits,
  maxBigInt,
  parseUsdUnitsOrZero,
} from '@/lib/money-bigint'

/** Official DEC-025 lifecycle states. A commission row may be split across several. */
export const OFFICIAL_COMMISSION_STATE_LABELS = {
  on_hold: 'On hold',
  pending_coverage: 'Pending coverage',
  converted: 'Converted to balance',
  withdrawal_requested: 'Withdrawal requested',
  withdrawn_released: 'External payout completed and released',
  not_issued: 'Not issued',
} as const

/** White-label customer lifecycle state labels for end-customer /referral views. */
export const CUSTOMER_COMMISSION_STATE_LABELS = {
  on_hold: 'Withdrawable',
  pending_coverage: 'Settlement processing',
  converted: 'Converted to balance',
  withdrawal_requested: 'Withdrawal requested',
  withdrawn_released: 'Withdrawn',
  not_issued: 'Not issued',
} as const

export type CommissionStateAudience = 'admin' | 'customer'

export type OfficialCommissionState =
  keyof typeof OFFICIAL_COMMISSION_STATE_LABELS

export type OfficialCommissionStateAmount = {
  state: string
  amount_usd: string
}

export type CommissionAmountFields = {
  amount_usd?: string
  clawed_usd?: string
  converted_usd?: string
  converted_clawed_usd?: string
  withdrawn_usd?: string
  frozen_usd?: string
  pending_withdrawal_usd?: string
  withdrawable_usd?: string
  official_states?: OfficialCommissionStateAmount[]
}

/** Derives official states from the row using exact 8-decimal fixed-point BigInt math. */
export function officialCommissionStates(
  row: CommissionAmountFields,
  withdrawnLiveUsd?: string
): OfficialCommissionStateAmount[] {
  if (row.official_states && row.official_states.length > 0) {
    return row.official_states
  }
  const amount = parseUsdUnitsOrZero(row.amount_usd)
  const clawed = parseUsdUnitsOrZero(row.clawed_usd)
  const converted = parseUsdUnitsOrZero(row.converted_usd)
  const convertedClawed = parseUsdUnitsOrZero(row.converted_clawed_usd)
  const withdrawnTotal = maxBigInt(0n, parseUsdUnitsOrZero(row.withdrawn_usd))
  const pendingWithdrawal = maxBigInt(
    0n,
    parseUsdUnitsOrZero(row.pending_withdrawal_usd ?? row.frozen_usd)
  )
  const convertedLive = maxBigInt(0n, converted - convertedClawed)
  const withdrawnLive =
    withdrawnLiveUsd === undefined
      ? withdrawnTotal
      : maxBigInt(0n, parseUsdUnitsOrZero(withdrawnLiveUsd))

  const hasExplicitWithdrawable =
    row.withdrawable_usd !== undefined && row.withdrawable_usd.trim() !== ''
  const onHold = hasExplicitWithdrawable
    ? maxBigInt(0n, parseUsdUnitsOrZero(row.withdrawable_usd))
    : maxBigInt(
        0n,
        amount - clawed - convertedLive - withdrawnLive - pendingWithdrawal
      )
  const uncovered = hasExplicitWithdrawable
    ? maxBigInt(
        0n,
        amount -
          clawed -
          onHold -
          pendingWithdrawal -
          convertedLive -
          withdrawnLive
      )
    : 0n

  const states: OfficialCommissionStateAmount[] = []
  const append = (state: OfficialCommissionState, units: bigint) => {
    if (units > 0n) {
      states.push({ state, amount_usd: formatUsdUnits(units) })
    }
  }
  append('on_hold', onHold)
  append('pending_coverage', uncovered)
  append('converted', convertedLive)
  append('withdrawal_requested', pendingWithdrawal)
  append('withdrawn_released', withdrawnTotal)
  return states
}

export function officialCommissionStateLabel(
  state: string,
  audience: CommissionStateAudience = 'admin'
): string {
  const labels =
    audience === 'customer'
      ? CUSTOMER_COMMISSION_STATE_LABELS
      : OFFICIAL_COMMISSION_STATE_LABELS
  if (Object.hasOwn(labels, state)) {
    return labels[state as OfficialCommissionState]
  }
  return state
}

/**
 * Formats a customer-safe commission reference without exposing internal
 * site IDs (`s<siteID>`) or invitee user IDs (`u<inviteeID>`).
 * Prefers backend-supplied `display_ref` when present.
 */
export function formatCustomerCommissionRef(row: {
  id: number
  trade_no?: string
  display_ref?: string
}): string {
  const displayRef = row.display_ref?.trim()
  if (displayRef) {
    return displayRef
  }
  const raw = row.trade_no?.trim() ?? ''
  if (!raw) {
    return `#${row.id}`
  }
  const lower = raw.toLowerCase()
  if (lower.startsWith('sconsume:') || lower.startsWith('consume:')) {
    const isoSlot = raw.match(/^s?consume:(\d{4}-\d{2}-\d{2}T\d{2})(?::|$)/i)
    if (isoSlot) {
      return `${isoSlot[1].replaceAll('T', ' ')}:00`
    }
    const compactSlot = raw.match(
      /^s?consume:(\d{4})(\d{2})(\d{2})(\d{2})(?::|$)/i
    )
    if (compactSlot) {
      return `${compactSlot[1]}-${compactSlot[2]}-${compactSlot[3]} ${compactSlot[4]}:00`
    }
    return `#${row.id}`
  }
  if (/(?:^|:)s\d+:u\d+(?::|$)/i.test(raw)) {
    return `#${row.id}`
  }
  return raw
}

/** Convert-to-balance stays limited to rows already marked available. */
export function canConvertCommissionToBalance(status: string) {
  return status === 'available'
}
