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
import type { AdtyMethodKind, AdtyOrder } from '../types'

/** The payment the wallet is running: a new order, or an existing one to resume. */
export type ActivePayment = {
  paymentScene?: string
  kind: AdtyMethodKind
  method: string
  /** Epay channel the customer picked; the order uses only this channel. */
  channelId?: number
  amount: number
  /** Set when resuming an order that already exists. */
  tradeNo?: string
  /** Snapshot of the quoted bonus rate so checkout rejects stale bonus rules. */
  expectedBonusRate?: string
}

export function resumePayment(order: AdtyOrder): ActivePayment {
  return {
    kind: order.payment_provider === 'bepusdt' ? 'usdt' : 'epay',
    method: order.payment_method,
    amount: Number(order.ext?.face_usd ?? order.amount),
    tradeNo: order.trade_no,
  }
}
