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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { updateServerClockFromResponseHeaders } from './lib/countdown'
import type { AdtyOrder, AdtyTopupBusiness } from './types'

type ApiResponse<T> = { success: boolean; message?: string; data: T }
type OrderWithOptionalServerTime = AdtyOrder & { server_time?: number }

/** Creates a USDT order at BEpusdt and returns its address and amount. */
export async function payWithBEpusdt(
  amount: number,
  chain: string,
  paymentScene = 'wallet_topup',
  business?: AdtyTopupBusiness,
  expectedBonusRate?: string
): Promise<AdtyOrder> {
  const payload: {
    amount: number
    chain: string
    business?: AdtyTopupBusiness
    payment_scene: string
    expected_bonus_rate?: string
  } = {
    amount,
    chain,
    business,
    payment_scene: paymentScene,
  }
  const trimmedRate = expectedBonusRate?.trim()
  if (trimmedRate) {
    payload.expected_bonus_rate = trimmedRate
  }
  const res = await api.post<ApiResponse<OrderWithOptionalServerTime>>(
    '/api/user/bepusdt/pay',
    payload
  )
  const order = requireServerSuccess(res.data).data
  updateServerClockFromResponseHeaders(res.headers, order?.server_time)
  return order
}

/** Creates an Alipay / WeChat order on the channel the customer picked. */
export async function payWithEpay(
  amount: number,
  method: string,
  channelId: number | undefined,
  device: 'pc' | 'mobile',
  paymentScene = 'wallet_topup',
  business?: AdtyTopupBusiness,
  expectedBonusRate?: string
): Promise<AdtyOrder> {
  const payload: {
    amount: number
    method: string
    device: 'pc' | 'mobile'
    business?: AdtyTopupBusiness
    channel_id?: number
    payment_scene: string
    expected_bonus_rate?: string
  } = {
    amount,
    method,
    device,
    business,
    channel_id: channelId,
    payment_scene: paymentScene,
  }
  const trimmedRate = expectedBonusRate?.trim()
  if (trimmedRate) {
    payload.expected_bonus_rate = trimmedRate
  }
  const res = await api.post<ApiResponse<OrderWithOptionalServerTime>>(
    '/api/adty/epay/pay',
    payload
  )
  const order = requireServerSuccess(res.data).data
  updateServerClockFromResponseHeaders(res.headers, order?.server_time)
  return order
}
