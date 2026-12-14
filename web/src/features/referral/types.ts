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
// Referral types, USD only. Money settings are null until the admin sets them (adty convention I).

export type ReferralAffiliate = {
  id: number
  user_id: number
  invite_code: string
  status: 'approved' | 'disabled'
  rate_override: number | null
  acquisition_enabled: boolean
  settlement_enabled: boolean
  withdrawal_enabled: boolean
  risk_reason: string
  risk_note: string
  site_owner_since: number
  created_at: number
}

type ReferralAccount = {
  pending_amount: number
  available_amount: number
  frozen_amount: number
  withdrawn_amount: number
}

export type ReferralProfile = {
  affiliate: ReferralAffiliate
  account: ReferralAccount
  /** Percent, "10" means 10%. Empty when no rate is set. */
  rate: string
  freeze_days: number
  /** Current hour estimated commission from unsettled paid-principal consumption (USD decimal string). */
  pending_hour_usd?: string
  pending_hour_needs_review?: boolean
  /** Net withdrawable amount after deducting cross-bucket pending_negative_usd (USD decimal string). */
  withdrawable_amount?: string
  /** Outstanding cross-bucket negative offset to be deducted before withdrawals/transfers (USD decimal string). */
  pending_negative_usd?: string
  min_withdraw_usd: number | null
  usdt_network_fees?: Record<string, string>
  usdt_withdraw_fee?: number | null
  withdraw_methods?: string[]
  withdraw_usdt_networks?: string[]
  cancel_window_minutes: number
  /** Empty when the CNY withdrawal rate is not set. */
  cny_rate: string
  cny_rate_updated_at: number
  enabled: boolean
  site_owner: boolean
  funnel: { clicks: number; signups: number; paying: number; earned: string }
}

type SiteCustomerReferralInvitee = {
  invitee_id: number
  invitee_username: string
  rate: string
  rate_percent?: string
  created_at: number
}

export type SiteCustomerReferralProfile = {
  site_id: number
  site_name: string
  site_status: string
  enabled: boolean
  funding_paused?: boolean
  affiliate_disabled?: boolean
  affiliate_status?: string
  rate_configured: boolean
  rate?: string
  rate_percent?: string
  observation_days?: number | null
  pending_hour_usd?: string
  pending_hour_needs_review?: boolean
  invite_code: string
  invite_url: string
  invited_count: number
  invites: SiteCustomerReferralInvitee[]
  has_inviter: boolean
  inviter_username?: string
  can_bind: boolean
}

export type ReferralCommissionStatus =
  | 'pending'
  | 'pending_coverage'
  | 'covered'
  | 'risk_held'
  | 'available'
  | 'frozen'
  | 'paid'
  | 'void'
  | 'clawed_back'

export type ReferralCommission = {
  id: number
  affiliate_id: number
  invitee_user_id: number
  source_type?: string
  source_trade_no: string
  base_amount: number
  rate: number
  commission_amount: number
  status: ReferralCommissionStatus
  settle_at: number
  created_at: number
}

export type WithdrawalAccountType = 'balance' | 'usdt' | 'alipay' | 'wechat'
export type ActiveWithdrawalAccountType = 'balance' | 'usdt' | 'alipay'

type ReferralWithdrawalStatus =
  | 'pending'
  | 'approved'
  | 'paid'
  | 'rejected'
  | 'canceled'

export type ReferralWithdrawal = {
  id: number
  affiliate_id: number
  user_id: number
  amount: number
  fee_amount: number
  net_amount: number
  account_type: WithdrawalAccountType
  account_name: string
  account_no: string
  account_network: string
  qr_image_url: string
  cny_rate: string
  cny_amount: string
  admin_note: string
  payment_txn_no: string
  payment_proof_url: string
  status: ReferralWithdrawalStatus
  reject_reason: string
  submitted_at: number
  paid_at: number
  can_cancel?: boolean
  cancel_deadline?: number
  cancel_reason?: string
}

export type WithdrawalRequest = {
  amount: string
  account_type: WithdrawalAccountType
  account_network?: string
  account_no?: string
  account_name?: string
  qr_image_url?: string
  expected_usdt_fee?: string
  expected_usdt_net?: string
  expected_cny_rate?: string
  idempotency_key: string
}

export type ReferralPage<T> = {
  page: number
  page_size: number
  total: number
  items: T[]
}

export type ReferralPublicSettings = {
  enabled: boolean
  default_rate: number | null
  freeze_days: number
  min_withdraw_usd: number | null
  usdt_network_fees?: Record<string, string>
  usdt_withdraw_fee?: number | null
  withdraw_methods?: string[]
  withdraw_usdt_networks?: string[]
  cookie_ttl_days: number
}
