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
// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { payWithBEpusdt, payWithEpay } from '../api-pay'
import {
  resetServerClockOffsetForTest,
  updateServerClockFromResponseHeaders,
  useNowSeconds,
} from '../lib/countdown'

vi.mock('@/lib/api', () => ({
  api: {
    post: vi.fn(),
  },
}))

afterEach(() => {
  cleanup()
  resetServerClockOffsetForTest()
  vi.restoreAllMocks()
})

describe('payment countdown server clock calibration & expected_bonus_rate', () => {
  it('immediately re-syncs useNowSeconds when server clock offset updates for a fast client clock', () => {
    const serverTimeSec = 1_750_000_000
    // Client clock is 5 minutes ahead of server, so without calibration the order looks expired.
    vi.spyOn(Date, 'now').mockReturnValue((serverTimeSec + 300) * 1000)

    const { result } = renderHook(() => useNowSeconds(false))
    expect(result.current).toBe(serverTimeSec + 300)

    act(() => {
      updateServerClockFromResponseHeaders(undefined, serverTimeSec)
    })

    expect(result.current).toBe(serverTimeSec)
  })

  it('calibrates server clock from response headers and forwards expected_bonus_rate in payWithBEpusdt & payWithEpay', async () => {
    const serverTimeSec = 1_750_000_500
    vi.spyOn(Date, 'now').mockReturnValue((serverTimeSec + 180) * 1000)

    const postMock = vi.mocked(api.post)
    postMock.mockResolvedValueOnce({
      headers: { date: new Date(serverTimeSec * 1000).toUTCString() },
      data: {
        success: true,
        data: { trade_no: 'ORD-USDT-1', server_time: serverTimeSec },
      },
    })

    await payWithBEpusdt(20, 'trc20', 'wallet_topup', undefined, '0.10')

    expect(postMock).toHaveBeenCalledWith(
      '/api/user/bepusdt/pay',
      expect.objectContaining({
        amount: 20,
        chain: 'trc20',
        expected_bonus_rate: '0.10',
      })
    )

    const { result } = renderHook(() => useNowSeconds(false))
    expect(result.current).toBe(serverTimeSec)

    postMock.mockResolvedValueOnce({
      headers: { date: new Date((serverTimeSec + 10) * 1000).toUTCString() },
      data: {
        success: true,
        data: { trade_no: 'ORD-EPAY-1' },
      },
    })

    await payWithEpay(50, 'alipay', 3, 'pc', 'wallet_topup', undefined, '0.15')
    expect(postMock).toHaveBeenLastCalledWith(
      '/api/adty/epay/pay',
      expect.objectContaining({
        amount: 50,
        method: 'alipay',
        channel_id: 3,
        expected_bonus_rate: '0.15',
      })
    )
  })
})
