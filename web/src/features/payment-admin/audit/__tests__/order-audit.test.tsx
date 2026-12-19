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
import { ManualCompleteDialog } from '../components/order-payment-dialogs'
import { OrderTraceTable } from '../components/order-trace-table'
import { PaymentOrphanReviewDialog } from '../components/payment-orphan-review-dialog'
import { SiteEarningReviewPanel } from '../components/site-earning-review-panel'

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

function expectReviewByteLimit(
  label: string,
  buttonName: string,
  limit: number
) {
  const input = screen.getByLabelText(label)
  const button = screen.getByRole<HTMLButtonElement>('button', {
    name: buttonName,
  })
  const exact = '凭'.repeat(Math.floor(limit / 3)) + 'a'.repeat(limit % 3)
  fireEvent.change(input, { target: { value: ` ${exact} ` } })
  expect(button.disabled).toBe(false)
  fireEvent.change(input, { target: { value: `${exact}a` } })
  expect(button.disabled).toBe(true)
  fireEvent.click(button)
  expect(requestVerificationMock).not.toHaveBeenCalled()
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

  it('preserves eight-decimal order amounts and credited and bonus totals', async () => {
    useAuthStore.getState().auth.setUser({
      id: 80,
      username: 'finance-reader',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { adty_finance: { read: true } } },
    })
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url.endsWith('/summary')
          ? {
              orders: 1,
              credited_usd: '987654321012.12345678',
              bonus_usd: '0.00000009',
              site_options: [],
            }
          : {
              items: [
                {
                  ...SAMPLE_ORDER,
                  face_usd: '1.00000001',
                  bonus_usd: '0.00499999',
                },
              ],
              total: 1,
              page: 1,
              page_size: 20,
            },
      },
    }))
    try {
      renderWithQuery(<RechargeAudit />)
      expect(await screen.findByText(SAMPLE_ORDER.trade_no)).toBeTruthy()
      expect(await screen.findByText('Credited face value')).toBeTruthy()
      const displayed = document.body.textContent?.replaceAll(',', '')
      expect.soft(displayed).toContain('$987654321012.12345678')
      expect.soft(displayed).toContain('$0.00000009')
      expect.soft(displayed).toContain('$1.00000001')
      expect.soft(displayed).toContain('$0.00499999')
    } finally {
      get.mockRestore()
    }
  })

  it('requests closed orders when the closed status is selected', async () => {
    useAuthStore.getState().auth.setUser({
      id: 80,
      username: 'finance-reader',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { adty_finance: { read: true } } },
    })
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url.endsWith('/summary')
          ? {
              orders: 0,
              credited_usd: '0',
              bonus_usd: '0',
              site_options: [],
              status_options: ['pending', 'closed'],
            }
          : { items: [], total: 0, page: 1, page_size: 20 },
      },
    }))
    try {
      renderWithQuery(<RechargeAudit />)
      const closed = await screen.findByRole<HTMLOptionElement>('option', {
        name: 'Order closed',
      })
      expect(closed.value).toBe('closed')
      fireEvent.change(screen.getByRole('combobox', { name: 'Status' }), {
        target: { value: closed.value },
      })
      await waitFor(() =>
        expect(get).toHaveBeenCalledWith(
          '/api/user/admin/finance/recharge-audit',
          { params: expect.objectContaining({ status: 'closed', p: 1 }) }
        )
      )
    } finally {
      get.mockRestore()
    }
  })

  it.each(['Proof (transaction hash or platform order number)', 'Note'])(
    'checks the UTF-8 byte limit for manual completion %s',
    (field) => {
      useAuthStore.getState().auth.setUser({
        id: 80,
        username: 'finance',
        role: ROLE.SUPER_ADMIN,
      })
      renderWithQuery(
        <ManualCompleteDialog
          order={{ ...SAMPLE_ORDER, actions: { complete: true, query: true } }}
          onOpenChange={vi.fn()}
          onDone={vi.fn()}
        />
      )
      fireEvent.change(screen.getByLabelText(/^Proof /), {
        target: { value: 'TX-1' },
      })
      fireEvent.change(screen.getByLabelText('Note'), {
        target: { value: 'verified' },
      })
      expectReviewByteLimit(field, 'Complete', 1024)
    }
  )

  it.each([
    ['Proof (transaction hash or platform order number)', 512],
    ['Note', 2000],
  ] as const)(
    'checks the UTF-8 byte limit for payment event %s',
    (field, limit) => {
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
      fireEvent.change(screen.getByLabelText('External reversal currency'), {
        target: { value: 'USD' },
      })
      fireEvent.change(screen.getByLabelText(/^Proof /), {
        target: { value: 'TX-1' },
      })
      fireEvent.change(screen.getByLabelText('Note'), {
        target: { value: 'verified' },
      })
      expectReviewByteLimit(field, 'Save review', limit)
    }
  )

  it('checks the UTF-8 byte limit for a site earning review reason', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [
            {
              operation_key: 'test-review',
              root_operation_key: 'test-task',
              site_id: 2,
              user_id: 55,
              quota: 500,
              created_at: 1700000000,
            },
          ],
          total: 1,
        },
      },
    })
    try {
      renderWithQuery(<SiteEarningReviewPanel canResolve />)
      fireEvent.click(await screen.findByRole('button', { name: 'Review' }))
      fireEvent.change(screen.getByLabelText('Original charge'), {
        target: { value: 'released' },
      })
      expectReviewByteLimit('Reason (required)', 'Save review', 1024)
    } finally {
      get.mockRestore()
    }
  })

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

  it.each(['pending_review', 'refunded'] as const)(
    'lets Root reconcile recorded evidence for a %s event using the original amount and proof',
    async (status) => {
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
      const post = vi.spyOn(api, 'post').mockResolvedValue({
        data: { success: true, data: { status: 'reversal_reconciled' } },
      })
      const onDone = vi.fn()
      try {
        renderWithQuery(
          <PaymentOrphanReviewDialog
            event={{
              id: 9,
              provider: 'epay',
              event_type: 'reversal',
              reference_id: 'ORD-100',
              status,
              reason: 'reversal',
              error: '',
              create_time: 1700000000,
              resolution_note: '',
              can_credit: false,
              review: {
                id: 5,
                status,
                trade_no: 'ORD-100',
                external_amount: '50',
                external_currency: 'USD',
                proof: 'TX-5',
                note: 'verified',
                created_at: 1700000100,
                operator_id: 4,
              },
            }}
            canReview
            onClose={vi.fn()}
            onDone={onDone}
          />
        )
        const action = screen.getByRole<HTMLButtonElement>('button', {
          name: 'Reconcile external reversal',
        })
        if (status === 'pending_review') {
          const amount = screen.getByLabelText(
            'Cumulative external reversal amount'
          )
          fireEvent.change(amount, { target: { value: '51' } })
          expect(action.disabled).toBe(true)
          fireEvent.change(amount, { target: { value: '50' } })
        }
        fireEvent.click(action)
        await waitFor(() => expect(onDone).toHaveBeenCalledOnce())
        expect(post).toHaveBeenCalledWith(
          '/api/user/admin/finance/payment-orphans/9/resolve',
          expect.objectContaining({
            status: 'refunded',
            external_amount: '50',
            proof: 'TX-5',
          }),
          expect.anything()
        )
      } finally {
        post.mockRestore()
      }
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

    expect(
      screen.queryByRole('button', { name: 'Reconcile external reversal' })
    ).toBeNull()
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
          bonus_usd: '0.00499999',
          bonus_quota: 2499,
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
    expect.soft(screen.queryByText('$0.00499999')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))

    expect
      .soft(screen.getByRole('dialog').textContent)
      .toContain('Bonus $0.00499999')
    fireEvent.change(screen.getByLabelText('Decision'), {
      target: { value: 'approve' },
    })
    expectReviewByteLimit('Review note', 'Confirm', 1024)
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

  it('allows Root to reject legacy pending gift fulfillments on closed subsites while keeping active pending rows read-only', async () => {
    getAdminGiftFulfillmentsMock.mockResolvedValue({
      total: 2,
      page: 1,
      page_size: 20,
      items: [
        {
          id: 51,
          trade_no: 'T-CLOSED-PENDING',
          user_id: 7,
          username: 'alice',
          site_id: 9,
          site_closed: true,
          bonus_usd: '5',
          bonus_quota: 2500000,
          original_source: 'earning',
          original_earning: '0',
          original_margin: '0',
          status: 'pending',
          reason: 'site gift guarantee is not covered',
          created_at: 1700000000,
          updated_at: 1700000000,
        },
        {
          id: 52,
          trade_no: 'T-ACTIVE-PENDING',
          user_id: 8,
          username: 'bob',
          site_id: 10,
          site_closed: false,
          bonus_usd: '3',
          bonus_quota: 1500000,
          original_source: 'earning',
          original_earning: '0',
          original_margin: '0',
          status: 'pending',
          reason: 'site gift guarantee is not covered',
          created_at: 1700000000,
          updated_at: 1700000000,
        },
      ],
    })
    reviewAdminGiftFulfillmentMock.mockResolvedValue({
      item: { id: 51, status: 'canceled' },
      fulfilled: false,
    })

    renderWithQuery(<GiftFulfillmentsPanel />)

    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Review' })).toHaveLength(1)
    })
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))

    expect(
      screen.queryByRole('option', { name: 'Approve and fulfill' })
    ).toBeNull()
    fireEvent.change(screen.getByLabelText('Review note'), {
      target: { value: 'closed subsite cleanup' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))

    await waitFor(() => {
      expect(reviewAdminGiftFulfillmentMock).toHaveBeenCalledWith(
        51,
        { action: 'reject', note: 'closed subsite cleanup' },
        'proof-123'
      )
    })
  })
})
