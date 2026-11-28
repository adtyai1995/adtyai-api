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
export type SettlementSummary = Pick<
  SettlementSheet,
  'id' | 'site_id' | 'business_day'
>

export type SettlementPage = {
  items: SettlementSummary[]
  total: number
}

export type SettlementSheet = {
  generated_at?: number
  legacy_coverage?: {
    id: number
    created_at: number
    before_usd: string
    after_usd: string
  }[]
  revisions?: {
    id: number
    before: SettlementSheet
    after: SettlementSheet
    sources?: string[]
    created_at: number
  }[]
  owner_self_use_topup_usd?: string
  owner_self_use_voucher_usd?: string
  owner_self_use_refund_usd?: string
  owner_transfer_usd?: string
  owner_self_use_usd?: string
  owner_self_use_cost_usd?: string
  id: number
  site_id: number
  business_day: string
  timezone: string
  day_start: number
  day_end: number
  event_watermark?: number
  batch_id?: string
  topup_face_usd: string
  paid_usd: string
  paid_by_currency: string
  consumption_usd: string
  supply_cost_usd: string
  spread_usd: string
  partner_referral_earning_usd?: string
  gift_reserve_usd: string
  gift_funding_usd: string
  gift_release_usd: string
  voucher_funding_usd?: string
  earning_to_margin_usd?: string
  margin_topup_usd?: string
  commission_paid_usd?: string
  commission_clawback_return_usd?: string
  trial_expense_usd: string
  commission_usd: string
  pending_coverage_unverified?: boolean
  pending_coverage_usd: string
  margin_delta_usd: string
  earnings_delta_usd: string
  earnings_available_delta_usd: string
  earnings_frozen_delta_usd: string
  withdrawal_usd: string
  withdrawal_fee_usd: string
  adjustment_usd: string
  anomaly_count: number
}
