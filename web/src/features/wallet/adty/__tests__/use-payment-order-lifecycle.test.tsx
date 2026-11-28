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
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { PaymentOrderStatusViews } from '../components/payment-order-status-views'
import type { AdtyOrder } from '../types'
import {
  usePaymentOrderLifecycle,
  type UsePaymentOrderLifecycleOptions,
} from '../use-payment-order-lifecycle'

const getAdtyOrderMock = vi.fn()
const cancelAdtyOrderMock = vi.fn()
const handleServerErrorMock = vi.fn()

vi.mock('../api', () => ({
  adtyTopupQueryKeys: {
    order: (tradeNo: string) => ['adty-topup', 'order', tradeNo] as const,
  },
  getAdtyOrder: (...args: unknown[]) => getAdtyOrderMock(...args),
  cancelAdtyOrder: (...args: unknown[]) => cancelAdtyOrderMock(...args),
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: (...args: unknown[]) => handleServerErrorMock(...args),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}))

function TestHarness(props: UsePaymentOrderLifecycleOptions) {
  const lifecycle = usePaymentOrderLifecycle(props)
  return (
    <div>
      <span data-testid='trade-no'>{lifecycle.tradeNo ?? ''}</span>
      <span data-testid='expired'>{String(lifecycle.expired)}</span>
      <span data-testid='active-pending'>{String(lifecycle.isActivePending)}</span>
      <span data-testid='resuming'>{String(lifecycle.isResuming)}</span>
      <PaymentOrderStatusViews
        ext={lifecycle.ext}
        status={lifecycle.status}
        expired={lifecycle.expired}
        isResuming={lifecycle.isResuming}
        isQueryError={lifecycle.isQueryError}
        queryError={lifecycle.queryError}
        onRetry={lifecycle.refetchOrder}
      />
    </div>
  )
}

function makePendingOrder(tradeNo: string, expireAt: number): AdtyOrder {
  return {
    id: 1,
    user_id: 1,
    trade_no: tradeNo,
    amount: 10,
    money: 10,
    status: 'pending',
    payment_method: 'usdt',
    payment_provider: 'usdt',
    create_time: expireAt - 60,
    complete_time: 0,
    ext: {
      trade_no: tradeNo,
      business: 'wallet_topup',
      provider: 'usdt',
      method: 'usdt',
      face_usd: '10.00',
      bonus_rate: '0',
      bonus_usd: '0.00',
      credit_quota: 5_000_000,
      pay_currency: 'USDT',
      pay_amount: '10.00',
      price_snapshot: '1',
      expire_at: expireAt,
      gateway_trade_id: '',
      pay_address: 'TTestAddress12345678901234567890123',
      pay_url: '',
      qr_code: '',
      url_scheme: '',
      channel_id: 1,
      paid_currency: '',
      paid_amount: '0',
      paid_tx_hash: '',
      refunded_at: 0,
    },
  }
}

describe('usePaymentOrderLifecycle & PaymentOrderStatusViews', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.useRealTimers()
    cleanup()
  })

  it('guards createOrder resolution and rejection after unmount so onClose is not invoked', async () => {
    let rejectCreate!: (reason: Error) => void
    const createOrder = vi.fn(
      () =>
        new Promise<AdtyOrder>((_resolve, reject) => {
          rejectCreate = reject
        })
    )
    const onClose = vi.fn()
    const onSettled = vi.fn()
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const view = render(
      <QueryClientProvider client={queryClient}>
        <TestHarness
          createOrder={createOrder}
          onClose={onClose}
          onSettled={onSettled}
        />
      </QueryClientProvider>
    )

    expect(screen.getByText('Creating the order...')).toBeTruthy()
    expect(screen.getByTestId('resuming').textContent).toBe('false')
    await waitFor(() => {
      expect(createOrder).toHaveBeenCalledTimes(1)
    })

    view.unmount()

    await act(async () => {
      rejectCreate(new Error('network abort'))
      await Promise.resolve()
    })

    expect(onClose).not.toHaveBeenCalled()
    expect(handleServerErrorMock).not.toHaveBeenCalled()
  })

  it('shows "Loading order..." when resuming an existing tradeNo without calling createOrder', async () => {
    getAdtyOrderMock.mockImplementation(() => new Promise(() => {}))
    const createOrder = vi.fn()
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <TestHarness
          tradeNo='ORD-EXISTING-1'
          createOrder={createOrder}
          onClose={vi.fn()}
          onSettled={vi.fn()}
        />
      </QueryClientProvider>
    )

    expect(createOrder).not.toHaveBeenCalled()
    expect(screen.getByTestId('resuming').textContent).toBe('true')
    expect(screen.getByText('Loading order...')).toBeTruthy()
  })

  it('stops 3s polling and countdown ticks immediately once the order expires locally', async () => {
    vi.useFakeTimers()
    const startMs = 1_700_000_000_000
    vi.setSystemTime(startMs)
    const expireAt = Math.floor(startMs / 1000) + 2

    getAdtyOrderMock.mockResolvedValue(makePendingOrder('ORD-EXP-1', expireAt))
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <TestHarness
          tradeNo='ORD-EXP-1'
          createOrder={vi.fn()}
          onClose={vi.fn()}
          onSettled={vi.fn()}
        />
      </QueryClientProvider>
    )

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })

    expect(getAdtyOrderMock).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('expired').textContent).toBe('false')
    expect(screen.getByTestId('active-pending').textContent).toBe('true')

    // Advance past expireAt (2s) -> local expiry kicks in before the first 3s poll
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2500)
    })

    expect(screen.getByTestId('expired').textContent).toBe('true')
    expect(screen.getByTestId('active-pending').textContent).toBe('false')

    const callsAtExpiry = getAdtyOrderMock.mock.calls.length

    // Advance another 15s -> polling must remain stopped
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000)
    })

    expect(getAdtyOrderMock.mock.calls.length).toBe(callsAtExpiry)
  })
})
