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
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { RechargeAudit } from '..'
import { GiftFulfillmentsPanel } from '../components/gift-fulfillments-panel'
import { OrderDetailDialog } from '../components/order-detail-dialog'
import { OrderTraceTable } from '../components/order-trace-table'
import { PaymentOrphanReviewDialog } from '../components/payment-orphan-review-dialog'

const {
  getOrderTraceMock,
  getAdminGiftFulfillmentsMock,
  reviewAdminGiftFulfillmentMock,
  requestVerificationMock,
} = vi.hoisted(() => ({
  getOrderTraceMock: vi.fn(),
  getAdminGiftFulfillmentsMock: vi.fn(),
  reviewAdminGiftFulfillmentMock: vi.fn(),
  requestVerificationMock: vi.fn(),
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getOrderTrace: (...args: unknown[]) => getOrderTraceMock(...args),
    getAdminGiftFulfillments: (...args: unknown[]) =>
      getAdminGiftFulfillmentsMock(...args),
    reviewAdminGiftFulfillment: (...args: unknown[]) =>
      reviewAdminGiftFulfillmentMock(...args),
  }
})

vi.mock(
  '@/features/auth/secure-verification/hooks/use-secure-verification',
  () => ({
    useSecureVerification: () => ({
      requestVerification: (...args: unknown[]) =>
        requestVerificationMock(...args),
      dialogProps: {
        open: false,
        onOpenChange: vi.fn(),
      },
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
  Dialog: (props: {
    open?: boolean
    title?: ReactNode
    description?: ReactNode
    children?: ReactNode
    footer?: ReactNode
  }) =>
    props.open ? (
      <div role='dialog'>
        <h2>{props.title}</h2>
        <p>{props.description}</p>
        {props.children}
        {props.footer}
      </div>
    ) : null,
}))

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: () => null,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    i18n: { language: 'en', resolvedLanguage: 'en' },
    t: (key: string, params?: Record<string, string | number>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
        key
      )
    },
  }),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

const SAMPLE_ORDER = {
  id: 1,
  user_id: 20,
  username: 'alice',
  site_id: 0,
  site_name: '',
  order_type: 'topup' as const,
  trade_no: 'ORD-100',
  payment_method: 'alipay',
  payment_provider: 'epay',
  status: 'success',
  create_time: 1700000000,
  complete_time: 1700000100,
  amount: 5000000,
  money: 10,
  has_ext: true,
  face_usd: '10.00',
  bonus_usd: '0.00',
  credit_quota: 5000000,
  pay_amount: '70.00',
  pay_currency: 'CNY',
  paid_amount: '70.00',
  paid_currency: 'CNY',
  paid_tx_hash: '',
  paid_source: 'callback',
  channel_id: 1,
  channel_name: 'Alipay',
  anomaly: '' as const,
  actions: { complete: false, query: false },
}

describe('Order audit details and payment reviews', () => {
  it.each([undefined, 17])(
    'requests owner orders and their details in the same archived site scope (%s)',
    async (archivedSiteId) => {
      const audit = await vi.importActual<typeof import('../api')>('../api')
      const get = vi.spyOn(api, 'get').mockResolvedValue({
        data: { success: true, data: {} },
      })
      try {
        await audit.getRechargeAudit(
          { page: 2, pageSize: 20 },
          true,
          archivedSiteId
        )
        await audit.getOrderTrace(
          'ORD-100',
          'payments',
          1,
          true,
          'topup',
          undefined,
          archivedSiteId
        )
        expect(get).toHaveBeenNthCalledWith(1, '/api/adty/site/orders', {
          params: expect.objectContaining({
            p: 2,
            archived_site_id: archivedSiteId,
          }),
        })
        expect(get).toHaveBeenNthCalledWith(
          2,
          '/api/adty/site/orders/ORD-100',
          {
            params: expect.objectContaining({
              section: 'payments',
              archived_site_id: archivedSiteId,
            }),
          }
        )
      } finally {
        get.mockRestore()
      }
    }
  )

  beforeEach(() => {
    requestVerificationMock.mockResolvedValue({ proof_token: 'proof-123' })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
    vi.clearAllMocks()
  })

  it.each([
    { role: ROLE.ADMIN, ownerMode: false, canReview: false },
    { role: ROLE.SUPER_ADMIN, ownerMode: false, canReview: true },
    { role: ROLE.SUPER_ADMIN, ownerMode: true, canReview: false },
  ])(
    'requests site earning reviews only for the Root finance workspace (role=$role, owner=$ownerMode)',
    async ({ role, ownerMode, canReview }) => {
      useAuthStore.getState().auth.setUser({
        id: 80,
        username: 'finance-reader',
        role,
        permissions: {
          admin_permissions: {
            adty_finance: { read: true, manual_credit: true },
          },
        },
      })
      getAdminGiftFulfillmentsMock.mockResolvedValue({ items: [], total: 0 })
      const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
        data: {
          success: true,
          data: url.endsWith('/summary')
            ? { orders: 0, credited_usd: '0', bonus_usd: '0', site_options: [] }
            : { items: [], total: 0, page: 1, page_size: 20 },
        },
      }))
      try {
        renderWithQuery(<RechargeAudit ownerMode={ownerMode} />)
        await waitFor(() => {
          expect(get).toHaveBeenCalledWith(
            ownerMode
              ? '/api/adty/site/orders'
              : '/api/user/admin/finance/recharge-audit',
            expect.anything()
          )
        })

        expect(
          get.mock.calls.some(
            ([url]) => url === '/api/user/admin/finance/site-earning-reviews'
          )
        ).toBe(canReview)
        expect(
          screen.queryByRole('heading', {
            name: 'Site earnings needing review',
          }) !== null
        ).toBe(canReview)
      } finally {
        get.mockRestore()
      }
    }
  )

  it('formats identities via formatUserIdentity across GiftFulfillmentsPanel, OrderTraceTable, and PaymentOrphanReviewDialog', async () => {
    getAdminGiftFulfillmentsMock.mockResolvedValue({
      total: 1,
      page: 1,
      page_size: 20,
      items: [
        {
          id: 1,
          trade_no: 'ORD-GIFT-1',
          user_id: 55,
          username: 'carol',
          site_id: 2,
          bonus_usd: '5.00',
          bonus_quota: 2500000,
          original_source: 'earnings',
          original_earning: '5.00',
          original_margin: '0',
          status: 'pending_review',
          reason: 'manual check',
          created_at: 1700000000,
          updated_at: 1700000000,
        },
      ],
    })

    renderWithQuery(
      <>
        <GiftFulfillmentsPanel />
        <OrderTraceTable
          entries={[
            {
              id: 7,
              kind: 'Manual refund',
              source: 'admin',
              status: 'completed',
              created_at: 1700000000,
              reference: 'RF-7',
              operator_id: 1,
              operator_username: 'root',
            },
          ]}
        />
        <PaymentOrphanReviewDialog
          event={{
            id: 9,
            provider: 'epay',
            event_type: 'charge.refunded',
            reference_id: 'ORD-100',
            status: 'pending_review',
            reason: 'reversal',
            error: '',
            create_time: 1700000000,
            resolution_note: '',
            can_credit: false,
            review: {
              id: 3,
              status: 'pending_review',
              note: 'checking',
              proof: 'TX-3',
              trade_no: 'ORD-100',
              external_amount: '10.00',
              external_currency: 'USD',
              created_at: 1700000100,
              operator_id: 4,
              operator_username: 'finance_ops',
            },
          }}
          canReview={false}
          onClose={vi.fn()}
          onDone={vi.fn()}
        />
      </>
    )

    await waitFor(() => {
      expect(screen.getByText('55 / carol')).toBeTruthy()
    })
    expect(screen.getByText(/1 \/ root/)).toBeTruthy()
    expect(screen.getByText('4 / finance_ops')).toBeTruthy()
    expect(document.body.textContent).not.toMatch(/refund/i)
  })

  it.each([false, true])(
    'shows the original order details without refund fields for ownerMode=%s',
    async (ownerMode) => {
      getOrderTraceMock.mockResolvedValue({
        order: { ...SAMPLE_ORDER, status: 'closed' },
        section: 'payments',
        sections: ['payments', 'wallet'],
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      })
      renderWithQuery(
        <OrderDetailDialog
          tradeNo='ORD-100'
          orderType='topup'
          userId={1}
          ownerMode={ownerMode}
          onClose={vi.fn()}
        />
      )

      expect(await screen.findByText('Order closed')).toBeTruthy()
      expect(screen.getByText('70.00 CNY / 70.00 CNY')).toBeTruthy()
      expect(
        screen.getByRole('option', { name: 'Wallet movements' })
      ).toBeTruthy()
      expect(document.body.textContent).not.toMatch(/refund/i)
    }
  )

  it('offers dismiss and general payment decisions for a pending event', () => {
    renderWithQuery(
      <PaymentOrphanReviewDialog
        event={{
          id: 9,
          provider: 'epay',
          event_type: 'reversal',
          reference_id: 'ORD-100',
          status: 'pending_review',
          reason: 'reversal',
          error: '',
          create_time: 1700000000,
          resolution_note: '',
          can_credit: false,
        }}
        canReview
        onClose={vi.fn()}
        onDone={vi.fn()}
      />
    )

    expect(screen.getByRole('option', { name: 'Reconciled' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'Never credited' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'Dismiss' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: /refund/i })).toBeNull()
    fireEvent.change(screen.getByLabelText('Review outcome'), {
      target: { value: 'dismissed' },
    })
    expect(screen.getByLabelText('Dismissal reason')).toBeTruthy()
    expect(document.body.textContent).not.toMatch(/refund/i)
  })

  it('requires step-up verification proof when reviewing a gift fulfillment', async () => {
    getAdminGiftFulfillmentsMock.mockResolvedValue({
      total: 1,
      page: 1,
      page_size: 20,
      items: [
        {
          id: 42,
          trade_no: 'ORD-GIFT-42',
          user_id: 55,
          username: 'carol',
          site_id: 2,
          bonus_usd: '5.00',
          bonus_quota: 2500000,
          original_source: 'earnings',
          original_earning: '5.00',
          original_margin: '0',
          status: 'pending_review',
          reason: 'late callback',
          created_at: 1700000000,
          updated_at: 1700000000,
        },
      ],
    })
    reviewAdminGiftFulfillmentMock.mockResolvedValue({
      item: { id: 42, status: 'fulfilled' },
      fulfilled: true,
    })

    renderWithQuery(<GiftFulfillmentsPanel />)

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Review' })).toBeTruthy()
    })
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))

    fireEvent.change(screen.getByLabelText('Decision'), {
      target: { value: 'approve' },
    })
    fireEvent.change(screen.getByLabelText('Review note'), {
      target: { value: '  verified payment  ' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))

    await waitFor(() => {
      expect(reviewAdminGiftFulfillmentMock).toHaveBeenCalledTimes(1)
    })
    expect(requestVerificationMock).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: 'adty.gift_fulfillment.review',
        context: { id: 42, action: 'approve', note: 'verified payment' },
      })
    )
    expect(reviewAdminGiftFulfillmentMock).toHaveBeenCalledWith(
      42,
      { action: 'approve', note: 'verified payment' },
      'proof-123'
    )
  })
})
