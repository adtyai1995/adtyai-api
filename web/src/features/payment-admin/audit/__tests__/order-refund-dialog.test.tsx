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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { AxiosError, AxiosHeaders } from 'axios'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ManualRefundRecord, RechargeAuditOrder } from '../api'
import {
  buildManualRefundStepPayload,
  isPositiveAmount,
} from '../components/order-action-helpers'
import { RefundDialog } from '../components/order-refund-dialog'

const previewTopupRefundMock = vi.fn()
const listTopupManualRefundsMock = vi.fn()
const refundTopupMock = vi.fn()
const runTopupManualRefundStepMock = vi.fn()
const getOrderTraceMock = vi.fn()
const requestVerificationMock = vi.fn()

vi.mock('../api', () => ({
  previewTopupRefund: (...args: unknown[]) => previewTopupRefundMock(...args),
  listTopupManualRefunds: (...args: unknown[]) =>
    listTopupManualRefundsMock(...args),
  refundTopup: (...args: unknown[]) => refundTopupMock(...args),
  runTopupManualRefundStep: (...args: unknown[]) =>
    runTopupManualRefundStepMock(...args),
  getOrderTrace: (...args: unknown[]) => getOrderTraceMock(...args),
}))

vi.mock(
  '@/features/auth/secure-verification/hooks/use-secure-verification',
  () => ({
    useSecureVerification: () => ({
      requestVerification: (...args: unknown[]) =>
        requestVerificationMock(...args),
      dialogProps: {},
    }),
  })
)

vi.mock(
  '@/features/auth/secure-verification/components/secure-verification-dialog',
  () => ({
    SecureVerificationDialog: () => null,
  })
)

vi.mock('@/components/dialog', () => ({
  Dialog: ({
    open,
    children,
    footer,
  }: {
    open?: boolean
    children?: ReactNode
    footer?: ReactNode
  }) =>
    open ? (
      <div role='dialog'>
        {children}
        <div>{footer}</div>
      </div>
    ) : null,
}))

vi.mock('@/stores/auth-store', () => ({
  useAuthStore: (selector: (s: { auth: { user: { id: number } } }) => unknown) =>
    selector({ auth: { user: { id: 99 } } }),
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: vi.fn(),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function makeOrder(): RechargeAuditOrder {
  return {
    id: 10,
    source_type: 'topup',
    order_type: 'topup',
    trade_no: 'TRD-REFUND-1',
    user_id: 7,
    username: 'alice',
    site_id: 0,
    site_name: 'Main',
    amount: 100,
    money: 100,
    status: 'success',
    payment_method: 'usdt',
    payment_provider: 'usdt',
    create_time: 1_700_000_000,
    complete_time: 1_700_000_100,
    has_ext: true,
    business: 'wallet_topup',
    face_usd: '100.00',
    bonus_usd: '0.00',
    credit_quota: 50_000_000,
    pay_currency: 'USDT',
    pay_amount: '100.00',
    paid_currency: 'USDT',
    paid_amount: '100.00',
    paid_tx_hash: '0xabc',
    paid_source: 'chain',
    channel_id: 1,
    channel_name: 'USDT',
    anomaly: '',
    actions: { query: false, complete: false, refund: true },
  }
}

function makeRefundRecord(id: string): ManualRefundRecord {
  return {
    refund_id: id,
    trade_no: 'TRD-REFUND-1',
    status: 'approved',
    request_usd: '20.00',
    refund_usd: '20.00',
    reason: 'customer request',
    payout_status: 'pending',
    approved_at: 1_700_000_250,
    created_at: 1_700_000_200,
    updated_at: 1_700_000_200,
    actions: {
      approve: false,
      reclaim: false,
      bonus: false,
      commission: false,
      payout: true,
      complete: false,
      terminate: true,
    },
  } as unknown as ManualRefundRecord
}

describe('order-action-helpers validation & date guard', () => {
  it('rejects zero, negative, and non-numeric refund amounts', () => {
    expect(isPositiveAmount('0')).toBe(false)
    expect(isPositiveAmount('0.00')).toBe(false)
    expect(isPositiveAmount('-5.00')).toBe(false)
    expect(isPositiveAmount('abc')).toBe(false)
    expect(isPositiveAmount('')).toBe(false)
    expect(isPositiveAmount('0.00000001')).toBe(true)
    expect(isPositiveAmount('25.50')).toBe(true)
  })

  it('guards against invalid payoutAt date strings without emitting NaN', () => {
    const invalid = buildManualRefundStepPayload({
      tradeNo: 'TRD-1',
      refundId: 'RF-1',
      step: 'payout',
      payoutIdempotencyKey: 'RF-1:payout',
      payoutStatus: 'success',
      payoutCurrency: 'USDT',
      payoutAmount: '10',
      payoutVoucher: 'tx-1',
      payoutAt: 'not-a-real-date',
      terminateNote: '',
    })
    expect(invalid.body.paid_at).toBe(0)
    expect(invalid.context.payout_at).toBeUndefined()

    const valid = buildManualRefundStepPayload({
      tradeNo: 'TRD-1',
      refundId: 'RF-1',
      step: 'payout',
      payoutIdempotencyKey: 'RF-1:payout',
      payoutStatus: 'success',
      payoutCurrency: 'USDT',
      payoutAmount: '10',
      payoutVoucher: 'tx-1',
      payoutAt: '2026-01-02T03:04:05Z',
      terminateNote: '',
    })
    expect(valid.body.paid_at).toBe(Math.floor(Date.parse('2026-01-02T03:04:05Z') / 1000))
    expect(valid.context.payout_at).toBe(valid.body.paid_at)
  })
})

describe('RefundDialog state reset & idempotency rotation', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getOrderTraceMock.mockResolvedValue({ items: [], total: 0, page_size: 20 })
    requestVerificationMock.mockResolvedValue({ proof_token: 'proof-ok' })
    previewTopupRefundMock.mockResolvedValue({
      facts: {
        trade_no: 'TRD-REFUND-1',
        face_usd: '100.00',
        bonus_usd: '0.00',
        manual_refunds: [],
      },
      commission_impacts: [],
    })
  })

  afterEach(() => {
    cleanup()
  })

  it('rejects "0.00" amount, binds apply idempotency key to payload, and rotates key on 409 conflict', async () => {
    listTopupManualRefundsMock.mockResolvedValue({
      facts: {
        trade_no: 'TRD-REFUND-1',
        face_usd: '100.00',
        bonus_usd: '0.00',
        manual_refunds: [],
      },
    })

    const conflictErr = new AxiosError(
      'Conflict',
      '409',
      undefined,
      undefined,
      {
        status: 409,
        statusText: 'Conflict',
        headers: new AxiosHeaders(),
        config: { headers: new AxiosHeaders() },
        data: { success: false, message: 'conflict' },
      }
    )
    refundTopupMock
      .mockRejectedValueOnce(new Error('transient network error'))
      .mockRejectedValueOnce(conflictErr)
      .mockResolvedValueOnce({ refund: { refund_id: 'RF-NEW' } })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <RefundDialog
          order={makeOrder()}
          onOpenChange={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )

    const amountInput = screen.getByLabelText('Refund amount in USD')
    const reasonInput = screen.getByLabelText('Reason (required)')
    const applyButton = screen.getByRole('button', {
      name: 'Apply refund',
    }) as HTMLButtonElement

    fireEvent.change(amountInput, { target: { value: '0.00' } })
    fireEvent.change(reasonInput, { target: { value: 'duplicate charge' } })
    expect(previewTopupRefundMock).not.toHaveBeenCalled()
    expect(applyButton.disabled).toBe(true)

    fireEvent.change(amountInput, { target: { value: '12.50' } })
    await waitFor(() => {
      expect(previewTopupRefundMock).toHaveBeenCalledTimes(1)
      expect(applyButton.disabled).toBe(false)
    })

    // Attempt 1 (transient failure)
    fireEvent.click(applyButton)
    await waitFor(() => expect(refundTopupMock).toHaveBeenCalledTimes(1))
    const key1 = refundTopupMock.mock.calls[0][2]

    // Attempt 2 (same payload -> reuses key1, returns 409)
    fireEvent.click(applyButton)
    await waitFor(() => expect(refundTopupMock).toHaveBeenCalledTimes(2))
    const key2 = refundTopupMock.mock.calls[1][2]
    expect(key2).toBe(key1)

    // Attempt 3 (after 409 -> rotates to a fresh idempotency key)
    fireEvent.click(applyButton)
    await waitFor(() => expect(refundTopupMock).toHaveBeenCalledTimes(3))
    const key3 = refundTopupMock.mock.calls[2][2]
    expect(key3).not.toBe(key1)
  })

  it('clears offline payout draft fields when switching selectedRefundId', async () => {
    listTopupManualRefundsMock.mockResolvedValue({
      facts: {
        trade_no: 'TRD-REFUND-1',
        face_usd: '100.00',
        bonus_usd: '0.00',
        manual_refunds: [makeRefundRecord('RF-A'), makeRefundRecord('RF-B')],
      },
    })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <RefundDialog
          order={makeOrder()}
          onOpenChange={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )

    const currencyInput = (await screen.findByLabelText(
      'Offline payout currency'
    )) as HTMLInputElement
    const voucherInput = screen.getByLabelText(
      'Offline payout voucher'
    ) as HTMLInputElement

    fireEvent.change(currencyInput, { target: { value: 'USDT' } })
    fireEvent.change(voucherInput, { target: { value: 'TX-HASH-RF-A' } })
    expect(currencyInput.value).toBe('USDT')
    expect(voucherInput.value).toBe('TX-HASH-RF-A')

    const refundSelect = screen.getByLabelText('Refund applications')
    fireEvent.change(refundSelect, { target: { value: 'RF-B' } })

    await waitFor(() => {
      expect(
        (screen.getByLabelText('Offline payout currency') as HTMLInputElement)
          .value
      ).toBe('')
      expect(
        (screen.getByLabelText('Offline payout voucher') as HTMLInputElement)
          .value
      ).toBe('')
    })
  })
})
