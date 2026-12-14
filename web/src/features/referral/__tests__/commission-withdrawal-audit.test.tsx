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
  within,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { WithdrawalPanel } from '../admin/components/withdrawal-panel'
import { CommissionWithdrawalPanel } from '../shared/commission-withdrawal-panel'

const { getOwnerCommissionWithdrawalsMock, requestVerificationMock } =
  vi.hoisted(() => ({
    getOwnerCommissionWithdrawalsMock: vi.fn(),
    requestVerificationMock: vi.fn(),
  }))

vi.mock('../shared/commission-withdrawal-api', async () => {
  const actual = await vi.importActual<
    typeof import('../shared/commission-withdrawal-api')
  >('../shared/commission-withdrawal-api')
  return {
    ...actual,
    getOwnerCommissionWithdrawals: (...args: unknown[]) =>
      getOwnerCommissionWithdrawalsMock(...args),
  }
})

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: requestVerificationMock,
    isActive: false,
    dialogProps: {},
  }),
  SecureVerificationDialog: () => null,
}))

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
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

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

const contractReview =
  "Before confirming payment, verify on the original network that the transfer used that network's designated USDT contract, paid the recipient address and exact net payout shown here, and succeeded with the required confirmations."
const chainEvidence =
  'A transaction with the same hash on another network does not prove this payout.'

beforeEach(() => {
  vi.clearAllMocks()
  requestVerificationMock.mockResolvedValue({ proof_token: 'payout-proof' })
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('CommissionWithdrawalPanel closed-site audit actor display', () => {
  afterEach(() => {
    cleanup()
    getOwnerCommissionWithdrawalsMock.mockReset()
  })

  it('formats closed-site audit actors with ID / username and preserves Unknown fallback', async () => {
    getOwnerCommissionWithdrawalsMock.mockResolvedValueOnce({
      total: 1,
      items: [
        {
          id: 501,
          site_id: 12,
          user_id: 88,
          username: 'cust88',
          created_at: 1700000000,
          reviewed_by: 3,
          reviewed_by_username: 'reviewerA',
          reviewed_at: 1700000100,
          paid_by: 4,
          paid_at: 1700000200,
          legacy_decision_by: 0,
          legacy_decision_at: 1700000050,
          can_cancel: false,
          cancel_deadline: 0,
          cancel_reason: '',
          amount_usd: '20.00',
          fee_usd: '0',
          net_usd: '20.00',
          method: 'usdt',
          network: 'TRC20',
          account_no: 'T123',
          account_name: '',
          qr_image_url: '',
          status: 'paid',
          payout_amount: '20.00',
          payout_currency: 'USDT',
          tx_id: 'tx-1',
          proof_note: '',
          reject_reason: '',
        },
      ],
    })

    renderWithQuery(<CommissionWithdrawalPanel closed />)

    await waitFor(() => {
      expect(
        screen.getByText(/Withdrawal reviewer 3 \/ reviewerA/)
      ).toBeTruthy()
      expect(screen.getByText(/Payment recorded by 4 \/ -/)).toBeTruthy()
      expect(screen.getByText(/Legacy decision record Unknown/)).toBeTruthy()
    })
    expect(screen.queryByText(/#3/)).toBeNull()
    expect(screen.queryByText(/#4/)).toBeNull()
  })

  it.each([
    { amount: 20.123456, net: 19.123456, payout: '19.123456 USDT' },
    { amount: 1.00000001, net: 0.00000001, payout: '0.00000001 USDT' },
  ])(
    'shows the original main-site $payout payout facts and chain verification before existing payment confirmation',
    async ({ amount, net, payout }) => {
      vi.spyOn(api, 'get').mockResolvedValue({
        data: {
          success: true,
          data: {
            total: 1,
            page: 1,
            page_size: 20,
            items: [
              {
                id: 77,
                affiliate_id: 2,
                user_id: 11,
                username: 'alice',
                amount,
                fee_amount: 1,
                net_amount: net,
                account_type: 'usdt',
                account_name: '',
                account_no: '0x1111111111111111111111111111111111111111',
                account_network: 'BEP20',
                qr_image_url: '',
                cny_rate: '',
                cny_amount: '',
                admin_note: '',
                payment_txn_no: '',
                payment_proof_url: '',
                status: 'approved',
                reject_reason: '',
                submitted_at: 1700000000,
                paid_at: 0,
              },
            ],
          },
        },
      })
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValue({ data: { success: true, data: {} } })
      renderWithQuery(<WithdrawalPanel canReview canPayout status='approved' />)
      fireEvent.click(
        await screen.findByRole('button', { name: 'Mark as paid' })
      )

      const dialog = within(screen.getByRole('dialog'))
      const details = within(
        dialog.getByRole('region', { name: 'USDT payout verification' })
      )
      expect(details.getByText('BEP20')).toBeTruthy()
      expect(
        details.getByText('0x1111111111111111111111111111111111111111')
      ).toBeTruthy()
      expect(details.getByText(payout)).toBeTruthy()
      expect(details.getByText(contractReview)).toBeTruthy()
      expect(details.getByText(chainEvidence)).toBeTruthy()
      fireEvent.change(dialog.getByLabelText('Transaction hash'), {
        target: { value: 'same-hash' },
      })
      fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))

      await waitFor(() =>
        expect(post).toHaveBeenCalledWith(
          '/api/user/admin/referral/withdrawals/77/pay',
          { txn_no: 'same-hash', proof_url: '', note: '' },
          expect.objectContaining({
            headers: { 'X-Security-Proof': 'payout-proof' },
          })
        )
      )
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.referral.admin.write',
          context: { action: 'withdrawal.pay', target_id: 77 },
        })
      )
    }
  )

  it.each([false, true])(
    'shows the saved invite payout snapshot and retains the closed=%s payment contract',
    async (closed) => {
      getOwnerCommissionWithdrawalsMock.mockResolvedValue({
        total: 1,
        items: [
          {
            id: 501,
            site_id: 12,
            user_id: 88,
            username: 'cust88',
            created_at: 1700000000,
            can_cancel: false,
            cancel_deadline: 0,
            cancel_reason: '',
            amount_usd: '20.12345678',
            fee_usd: '1',
            net_usd: '19.12345678',
            method: 'usdt',
            network: 'POLYGON',
            account_no: '0x2222222222222222222222222222222222222222',
            account_name: '',
            qr_image_url: '',
            status: 'approved',
            payout_amount: '19.12345678',
            payout_currency: 'USDT',
            tx_id: '',
            proof_note: '',
            reject_reason: '',
          },
        ],
      })
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValue({ data: { success: true, data: { paid: true } } })
      renderWithQuery(<CommissionWithdrawalPanel closed={closed} canPay />)
      fireEvent.click(
        await screen.findByRole('button', { name: 'Mark as paid' })
      )

      const dialog = within(screen.getByRole('dialog'))
      const details = within(
        dialog.getByRole('region', { name: 'USDT payout verification' })
      )
      expect(details.getByText('Polygon')).toBeTruthy()
      expect(
        details.getByText('0x2222222222222222222222222222222222222222')
      ).toBeTruthy()
      expect(details.getByText('19.12345678 USDT')).toBeTruthy()
      expect(details.getByText(contractReview)).toBeTruthy()
      expect(details.getByText(chainEvidence)).toBeTruthy()
      fireEvent.change(dialog.getByLabelText('Transaction hash'), {
        target: { value: 'same-hash' },
      })
      fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))

      await waitFor(() =>
        expect(post).toHaveBeenCalledWith(
          closed
            ? '/api/user/admin/referral/closed-site-withdrawals/501/paid'
            : '/api/adty/site/commission-withdrawals/501/paid',
          { tx_id: 'same-hash', proof: '' },
          expect.objectContaining({
            headers: { 'X-Security-Proof': 'payout-proof' },
          })
        )
      )
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: closed ? 'adty.referral.admin.write' : 'site.owner.manage',
        })
      )
    }
  )
})
