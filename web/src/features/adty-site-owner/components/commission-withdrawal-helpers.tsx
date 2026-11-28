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
import type { StatusVariant } from '@/components/status-badge'
import { formatUsd } from '@/features/adty-site-shared/money-bigint'
import {
  WITHDRAWAL_STATUS_LABELS,
  WITHDRAWAL_STATUS_VARIANTS,
  WITHDRAWAL_TARGET_LABELS,
  type SharedWithdrawalStatus,
} from '@/features/adty-site-shared/withdrawal-shared'

import type { SiteInviteCommissionWithdrawal } from '../api'

export type CommissionWithdrawalRow = SiteInviteCommissionWithdrawal & {
  legacy_decision_by_username?: string
  reviewed_by_username?: string
  paid_by_username?: string
  failure_by_username?: string
}

export type CommissionImagePreviewInfo = {
  url: string
  title: string
  description?: string
}

export const COMMISSION_WITHDRAWAL_STATUS_OPTIONS: SharedWithdrawalStatus[] = [
  'pending',
  'approved',
  'paid',
  'rejected',
  'canceled',
]

export function commissionWithdrawalMethodLabel(method: string): string {
  if (method === 'wxpay') return WITHDRAWAL_TARGET_LABELS.wechat
  if (method in WITHDRAWAL_TARGET_LABELS) {
    return WITHDRAWAL_TARGET_LABELS[
      method as keyof typeof WITHDRAWAL_TARGET_LABELS
    ]
  }
  return method
}

export function commissionWithdrawalStatusLabel(status: string): string {
  if (status in WITHDRAWAL_STATUS_LABELS) {
    return WITHDRAWAL_STATUS_LABELS[
      status as keyof typeof WITHDRAWAL_STATUS_LABELS
    ]
  }
  return status
}

export function commissionWithdrawalStatusVariant(
  status: string
): StatusVariant {
  if (status in WITHDRAWAL_STATUS_VARIANTS) {
    return WITHDRAWAL_STATUS_VARIANTS[
      status as keyof typeof WITHDRAWAL_STATUS_VARIANTS
    ]
  }
  return 'neutral'
}

export function formatCommissionPayoutDisplay(
  row: CommissionWithdrawalRow,
  locale?: string
): string {
  if (row.payout_amount !== '') {
    return `${row.payout_amount} ${row.payout_currency}`.trim()
  }
  if (row.method === 'usdt' && row.net_usd) {
    return `${row.net_usd} USDT`
  }
  return formatUsd(
    Number(row.amount_usd || 0),
    locale,
    row.method === 'usdt' ? 6 : 2
  )
}
