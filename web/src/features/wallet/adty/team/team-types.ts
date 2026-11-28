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
import { ORDER_STATUS_LABELS } from '../lib/methods'
import type { AdtyOrder, AdtyOrderExt, AdtyOrderStatus } from '../types'

export type TeamMember = {
  user_id: number
  username: string
  role: string
  status: string
  independent_employee?: boolean
}

export type TeamKey = {
  token_id: number
  name: string
  user_id: number
  status: string
  binding_status?: string
}

export type TeamMine = {
  team_id: number
  name: string
  site_id?: number
  source_site_id?: number
  role: string
  independent_employee?: boolean
  discount?: string
  shared_quota: number
  status: string
  closed_at?: number
  members?: TeamMember[]
  keys?: TeamKey[]
}

export type TeamInvite = {
  id: number
  created_by: number
  created_at: number
  expires_at: number
  used_by: number
  used_at: number
  revoked_by: number
  revoked_at: number
  status: string
}

export type TeamTopupRow = AdtyOrderExt & {
  status?: AdtyOrderStatus | string
  created_at?: number
  create_time?: number
}

export type TeamLedgerRow = {
  id: number
  team_id: number
  delta_quota: number
  balance_before: number
  balance_after: number
  type: string
  ref_id: string
  actor_user_id: number
  actor_username?: string
  created_at: number
}

export type TeamActionRunner = (action: () => Promise<void>) => Promise<void>

export const TEAM_LEDGER_PAGE_SIZE = 10

export const TEAM_KEY_STATUS_LABELS: Record<string, string> = {
  active: 'Active',
  disabled: 'Disabled',
  expired: 'Expired',
  exhausted: 'Exhausted',
  deleted: 'Deleted',
  left: 'Revoked',
}

export const MEMBER_STATUS_LABELS: Record<string, string> = {
  active: 'Active',
  disabled: 'Disabled',
  left: 'Left the team',
  deleted: 'Deleted',
}

export const INVITE_STATUS_LABELS: Record<string, string> = {
  outstanding: 'Outstanding',
  expired: 'Expired',
  used: 'Used',
  revoked: 'Revoked',
}

const EMPTY_ORDER_EXT: AdtyOrderExt = {
  trade_no: '',
  provider: '',
  method: '',
  face_usd: '0',
  bonus_rate: '0',
  bonus_usd: '0',
  credit_quota: 0,
  pay_amount: '0',
  pay_currency: '',
  price_snapshot: '0',
  expire_at: 0,
  gateway_trade_id: '',
  pay_address: '',
  pay_url: '',
  qr_code: '',
  url_scheme: '',
  channel_id: 0,
  paid_amount: '0',
  paid_currency: '',
  paid_tx_hash: '',
  refunded_at: 0,
}

export function formatFixedPayAmount(raw: string): string {
  const num = Number(raw)
  if (!Number.isFinite(num)) return raw
  const trimmed = raw.trim()
  const dotIndex = trimmed.indexOf('.')
  if (dotIndex >= 0 && trimmed.length - dotIndex - 1 > 2) {
    return trimmed
  }
  return num.toFixed(2)
}

export function isTeamOrderExpired(order: TeamTopupRow, nowSec: number): boolean {
  return (order.expire_at ?? 0) > 0 && order.expire_at <= nowSec
}

export function canResumeTeamOrder(order: TeamTopupRow): boolean {
  const hasCheckout = Boolean(
    order.pay_address || order.pay_url || order.qr_code || order.url_scheme
  )
  return (
    hasCheckout ||
    (Boolean(order.method) &&
      order.method !== 'team' &&
      !(order.provider === 'adty_epay' && !order.channel_id))
  )
}

function isAdtyOrderStatus(value: string): value is AdtyOrderStatus {
  return Object.hasOwn(ORDER_STATUS_LABELS, value)
}

export function resolveTeamTopupStatus(
  order: TeamTopupRow,
  activePendingTradeNos: ReadonlySet<string>,
  nowSec: number
): AdtyOrderStatus {
  if (order.status && isAdtyOrderStatus(order.status)) {
    if (order.status === 'pending' && isTeamOrderExpired(order, nowSec)) {
      return 'expired'
    }
    return order.status
  }
  if (activePendingTradeNos.has(order.trade_no)) return 'pending'
  if ((order.refunded_at ?? 0) > 0) return 'refunded'
  if (Number(order.paid_amount) > 0) return 'success'
  if (isTeamOrderExpired(order, nowSec)) return 'expired'
  return 'canceled'
}

export function isUsdtTeamCheckout(checkout: AdtyOrderExt): boolean {
  return (
    checkout.provider === 'bepusdt' || checkout.method.startsWith('usdt.')
  )
}

export function buildReturnedCheckout(order: AdtyOrder): AdtyOrderExt {
  return {
    ...EMPTY_ORDER_EXT,
    ...(order.ext ?? {}),
    trade_no: order.trade_no,
    provider: order.payment_provider,
    method: order.payment_method,
    face_usd: order.ext?.face_usd ?? String(order.amount),
  }
}
