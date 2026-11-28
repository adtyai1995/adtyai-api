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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  resetServerClockOffsetForTest,
  updateServerClockFromResponseHeaders,
} from '../lib/countdown'
import type { AdtyOrder } from '../types'
import { usePaymentOrderLifecycle } from '../use-payment-order-lifecycle'

const { getAdtyOrderMock } = vi.hoisted(() => ({
  getAdtyOrderMock: vi.fn(),
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getAdtyOrder: (...args: unknown[]) => getAdtyOrderMock(...args),
    cancelAdtyOrder: vi.fn(),
  }
})

function createWrapper() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    )
  }
}

function buildOrder(
  overrides: Partial<AdtyOrder> & { expire_at: number }
): AdtyOrder {
  const { expire_at, ext, ...rest } = overrides
  const tradeNo = rest.trade_no ?? 'ORD-TEST'
  return {
    id: 1,
    user_id: 7,
    trade_no: tradeNo,
    payment_method: 'usdt',
    payment_provider: 'bepusdt',
    status: 'pending',
    create_time: expire_at - 300,
    complete_time: 0,
    amount: 10,
    money: 10,
    ...rest,
    ext: {
      trade_no: tradeNo,
      provider: 'bepusdt',
      method: 'usdt',
      face_usd: '10',
      bonus_rate: '0',
      bonus_usd: '0',
      credit_quota: 5_000_000,
      pay_amount: '10',
      pay_currency: 'USDT',
      price_snapshot: '1',
      expire_at,
      gateway_trade_id: '',
      pay_address: '',
      pay_url: '',
      qr_code: '',
      url_scheme: '',
      channel_id: 0,
      paid_amount: '',
      paid_currency: '',
      paid_tx_hash: '',
      refunded_at: 0,
      ...ext,
    },
  }
}

describe('usePaymentOrderLifecycle clock skew & visibility recovery', () => {
  beforeEach(() => {
    resetServerClockOffsetForTest()
    getAdtyOrderMock.mockReset()
  })

  afterEach(() => {
    cleanup()
    resetServerClockOffsetForTest()
  })

  it('uses server Date header clock offset so fast client clocks do not mark pending orders expired early', async () => {
    const clientNowSec = Math.floor(Date.now() / 1000)
    // Simulate a client clock running 10 minutes ahead of server time.
    const serverNowSec = clientNowSec - 600
    updateServerClockFromResponseHeaders({
      date: new Date(serverNowSec * 1000).toUTCString(),
    })

    // Order expires 5 minutes from real server time (which looks 5 minutes in the past to the skewed client).
    const pendingOrder = buildOrder({
      id: 1,
      trade_no: 'ORD-SKEW-001',
      status: 'pending',
      amount: 10,
      payment_method: 'usdt',
      create_time: serverNowSec - 10,
      expire_at: serverNowSec + 300,
    })
    getAdtyOrderMock.mockResolvedValue(pendingOrder)

    const { result } = renderHook(
      () =>
        usePaymentOrderLifecycle({
          tradeNo: 'ORD-SKEW-001',
          createOrder: vi.fn(),
          onClose: vi.fn(),
          onSettled: vi.fn(),
        }),
      { wrapper: createWrapper() }
    )

    await waitFor(() => {
      expect(result.current.order?.trade_no).toBe('ORD-SKEW-001')
    })

    expect(result.current.expired).toBe(false)
    expect(result.current.isActivePending).toBe(true)
  })

  it('rechecks server status on visibilitychange even after local countdown reached expiry and settles when paid', async () => {
    const nowSec = Math.floor(Date.now() / 1000)
    const expiredPendingOrder = buildOrder({
      id: 2,
      trade_no: 'ORD-VIS-001',
      status: 'pending',
      amount: 20,
      payment_method: 'alipay',
      payment_provider: 'epay',
      create_time: nowSec - 900,
      expire_at: nowSec - 10,
    })
    const paidOrder: AdtyOrder = {
      ...expiredPendingOrder,
      status: 'success',
    }

    // Initial load + automatic local-expiry confirmation both return pending;
    // returning to the page after paying in external app receives `success`.
    getAdtyOrderMock
      .mockResolvedValueOnce(expiredPendingOrder)
      .mockResolvedValueOnce(expiredPendingOrder)
      .mockResolvedValueOnce(paidOrder)

    const onSettled = vi.fn()
    const { result } = renderHook(
      () =>
        usePaymentOrderLifecycle({
          tradeNo: 'ORD-VIS-001',
          createOrder: vi.fn(),
          onClose: vi.fn(),
          onSettled,
        }),
      { wrapper: createWrapper() }
    )

    await waitFor(() => {
      expect(result.current.expired).toBe(true)
      expect(getAdtyOrderMock).toHaveBeenCalledTimes(2)
    })
    expect(onSettled).not.toHaveBeenCalled()

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => 'visible',
    })
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'))
    })

    await waitFor(() => {
      expect(result.current.status).toBe('success')
      expect(onSettled).toHaveBeenCalledTimes(1)
    })
    expect(getAdtyOrderMock).toHaveBeenCalledTimes(3)
  })
})
