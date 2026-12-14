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

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SiteFundPanel } from '../components/site-fund-panel'
import { SitePartnerReferralCard } from '../components/site-partner-referral-card'
import { SiteWithdrawalsPanel } from '../components/site-withdrawals-panel'
import type { AdminSite } from '../types'

const {
  requestVerificationMock,
  creditAdminSiteMarginMock,
  markSiteWithdrawalPayingMock,
  markSiteWithdrawalPaidMock,
  updateSitePartnerReferralMock,
  getAdminSiteWalletsMock,
  getAdminFundAnomaliesMock,
  getAdminSiteWalletLedgerMock,
  getAdminAnomalyDispositionsMock,
  getAdminSiteWithdrawalsMock,
} = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
  creditAdminSiteMarginMock: vi.fn(),
  markSiteWithdrawalPayingMock: vi.fn(),
  markSiteWithdrawalPaidMock: vi.fn(),
  updateSitePartnerReferralMock: vi.fn(),
  getAdminSiteWalletsMock: vi.fn(),
  getAdminFundAnomaliesMock: vi.fn(),
  getAdminSiteWalletLedgerMock: vi.fn(),
  getAdminAnomalyDispositionsMock: vi.fn(),
  getAdminSiteWithdrawalsMock: vi.fn(),
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: (...args: unknown[]) =>
      requestVerificationMock(...args),
    dialogProps: {
      state: { phase: 'idle' },
      onCancel: vi.fn(),
      onRetry: vi.fn(),
      onInputChange: vi.fn(),
      onVerify: vi.fn(),
    },
  }),
  SecureVerificationDialog: () => null,
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    creditAdminSiteMargin: (...args: unknown[]) =>
      creditAdminSiteMarginMock(...args),
    markSiteWithdrawalPaying: (...args: unknown[]) =>
      markSiteWithdrawalPayingMock(...args),
    markSiteWithdrawalPaid: (...args: unknown[]) =>
      markSiteWithdrawalPaidMock(...args),
    updateSitePartnerReferral: (...args: unknown[]) =>
      updateSitePartnerReferralMock(...args),
    getAdminSiteWallets: (...args: unknown[]) =>
      getAdminSiteWalletsMock(...args),
    getAdminFundAnomalies: (...args: unknown[]) =>
      getAdminFundAnomaliesMock(...args),
    getAdminSiteWalletLedger: (...args: unknown[]) =>
      getAdminSiteWalletLedgerMock(...args),
    getAdminAnomalyDispositions: (...args: unknown[]) =>
      getAdminAnomalyDispositionsMock(...args),
    getAdminSiteWithdrawals: (...args: unknown[]) =>
      getAdminSiteWithdrawalsMock(...args),
  }
})

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>)
}

const baseSite = {
  id: 42,
  subdomain: 'alpha',
  root_domain: 'example.com',
  host: 'alpha.example.com',
  owner_user_id: 7,
  owner_username: 'owner_alpha',
  status: 'active',
  cost_factor: '0.8',
  brand: '{}',
  created_at: 1_750_000_000,
  updated_at: 1_750_000_000,
  referrer_site_id: 11,
  referrer_rate: '5',
  partner_code: 'PARTNER42',
} as AdminSite

const baseWithdrawal = {
  id: 88,
  site_id: 42,
  subdomain: 'alpha',
  owner_user_id: 7,
  owner_username: 'owner_alpha',
  amount_usd: '120.00',
  fee_usd: '1.00',
  net_usd: '119.00',
  payout_amount: '119.00',
  payout_currency: 'USDT',
  rate: '1',
  method: 'usdt',
  network: 'trc20',
  account_no: 'T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb',
  account_name: '',
  status: 'pending',
  attempt_number: 1,
  attempt_open: false,
  created_at: 1_750_000_100,
}

beforeEach(() => {
  vi.clearAllMocks()
  requestVerificationMock.mockReset()
  markSiteWithdrawalPaidMock.mockReset()
  useAuthStore.setState((prev) => ({
    ...prev,
    auth: {
      ...prev.auth,
      user: {
        id: 1,
        username: 'root',
        role: ROLE.SUPER_ADMIN,
      } as never,
    },
  }))
  getAdminSiteWalletsMock.mockResolvedValue([])
  getAdminFundAnomaliesMock.mockResolvedValue([])
  getAdminSiteWalletLedgerMock.mockResolvedValue({ items: [], total: 0 })
  getAdminAnomalyDispositionsMock.mockResolvedValue({ items: [], total: 0 })
  getAdminSiteWithdrawalsMock.mockResolvedValue({
    items: [baseWithdrawal],
    total: 1,
  })
})

afterEach(() => {
  cleanup()
})

describe('Root financial step-up verifications (P0)', () => {
  it.each(['site_owner', 'site_owner_margin_refund'])(
    'shows the original %s USDT chain, recipient and payout snapshot before recording payment',
    async (domain) => {
      getAdminSiteWithdrawalsMock.mockResolvedValue({
        items: [
          {
            ...baseWithdrawal,
            domain,
            status: 'paying',
            attempt_open: true,
            network: 'xlayer',
            account_no: '0x3333333333333333333333333333333333333333',
            net_usd: '1.00000001',
            payout_amount: '1.000001',
            platform_supplement_usd: '0.00000099',
          },
        ],
        total: 1,
      })
      requestVerificationMock.mockResolvedValueOnce({
        proof_token: 'chain-proof',
      })
      markSiteWithdrawalPaidMock.mockResolvedValueOnce({})
      renderWithQuery(<SiteWithdrawalsPanel />)
      fireEvent.click(
        await screen.findByRole('button', { name: 'Record payout' })
      )

      const dialog = within(screen.getByRole('dialog'))
      const details = within(
        dialog.getByRole('region', { name: 'USDT payout verification' })
      )
      expect(details.getByText('X Layer')).toBeTruthy()
      expect(
        details.getByText('0x3333333333333333333333333333333333333333')
      ).toBeTruthy()
      expect(details.getByText('1.000001 USDT')).toBeTruthy()
      expect(details.queryByText('1.00000001 USDT')).toBeNull()
      expect(
        details.getByText(
          "Before confirming payment, verify on the original network that the transfer used that network's designated USDT contract, paid the recipient address and exact net payout shown here, and succeeded with the required confirmations."
        )
      ).toBeTruthy()
      expect(
        details.getByText(
          'A transaction with the same hash on another network does not prove this payout.'
        )
      ).toBeTruthy()
      fireEvent.change(dialog.getByLabelText('Transaction hash'), {
        target: { value: 'same-hash' },
      })
      fireEvent.click(dialog.getByRole('button', { name: 'Record payout' }))

      await waitFor(() =>
        expect(markSiteWithdrawalPaidMock).toHaveBeenCalledWith(
          88,
          { attempt_number: 1, tx_id: 'same-hash', proof: '' },
          'chain-proof'
        )
      )
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.site_withdrawal.review',
          context: {
            id: 88,
            action: 'paid',
            attempt_number: 1,
            tx_id: 'same-hash',
          },
        })
      )
    }
  )

  it('caps the direct credit reason at the 200 characters the server accepts before step-up', async () => {
    renderWithQuery(<SiteFundPanel siteId={42} siteStatus='active' />)

    const reasonInput = (await screen.findByLabelText(
      'Reason'
    )) as HTMLInputElement

    expect(reasonInput.maxLength).toBe(200)
  })

  it('requires adty.admin.site_margin with canonicalized amount_usd and aborts when cancelled', async () => {
    requestVerificationMock.mockResolvedValueOnce(null)
    renderWithQuery(<SiteFundPanel siteId={42} siteStatus='active' />)

    const amountInput = await screen.findByLabelText('Amount')
    fireEvent.change(amountInput, { target: { value: '100.00' } })
    const reasonInput = screen.getByLabelText('Reason')
    fireEvent.change(reasonInput, { target: { value: 'Bank wire #1' } })

    const submitBtn = screen.getByRole('button', {
      name: 'Credit margin directly',
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site_margin',
          context: expect.objectContaining({
            site_id: 42,
            amount_usd: '100',
            reason: 'Bank wire #1',
            idempotency_key: expect.any(String),
          }),
        })
      )
    })
    expect(creditAdminSiteMarginMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-margin-123',
    })
    creditAdminSiteMarginMock.mockResolvedValueOnce({ balance: '100' })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(creditAdminSiteMarginMock).toHaveBeenCalledWith(
        42,
        expect.objectContaining({
          amount_usd: '100',
          reason: 'Bank wire #1',
        }),
        expect.any(String),
        'proof-margin-123'
      )
    })
  })

  it('requires adty.site_withdrawal.review before marking a site withdrawal as paying', async () => {
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-wd-456',
    })
    markSiteWithdrawalPayingMock.mockResolvedValueOnce({})
    renderWithQuery(<SiteWithdrawalsPanel />)

    const payingBtn = await screen.findByRole('button', {
      name: 'Mark paying',
    })
    fireEvent.click(payingBtn)

    const confirmButtons = await screen.findAllByRole('button', {
      name: 'Mark paying',
    })
    const confirmBtn = confirmButtons.at(-1)
    expect(confirmBtn).toBeDefined()
    if (confirmBtn) {
      fireEvent.click(confirmBtn)
    }

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.site_withdrawal.review',
          context: {
            id: 88,
            action: 'paying',
            attempt_number: 1,
          },
        })
      )
    })
    await waitFor(() => {
      expect(markSiteWithdrawalPayingMock).toHaveBeenCalledWith(
        88,
        1,
        'proof-wd-456'
      )
    })
  })

  it('shows an eight-decimal platform supplement only on withdrawals with a positive supplement', async () => {
    getAdminSiteWithdrawalsMock.mockResolvedValueOnce({
      items: [
        {
          ...baseWithdrawal,
          subdomain: 'final-clearance',
          amount_usd: '1.00000001',
          fee_usd: '0',
          net_usd: '1.00000001',
          payout_amount: '1.000001',
          platform_supplement_usd: '0.00000099',
        },
        {
          ...baseWithdrawal,
          id: 89,
          subdomain: 'zero-supplement',
          platform_supplement_usd: '0.00000000',
        },
        { ...baseWithdrawal, id: 90, subdomain: 'legacy-withdrawal' },
      ],
      total: 3,
    })

    renderWithQuery(<SiteWithdrawalsPanel />)

    const clearance = within(
      await screen.findByRole('row', { name: /final-clearance/ })
    )
    expect(clearance.getByText('1.00000001 USD')).toBeTruthy()
    expect(clearance.getByText('1.000001 USDT')).toBeTruthy()
    expect(
      clearance.getByText(/Platform supplement.*0\.00000099 USD/)
    ).toBeTruthy()

    for (const site of ['zero-supplement', 'legacy-withdrawal']) {
      const row = within(screen.getByRole('row', { name: new RegExp(site) }))
      expect(row.queryByText(/Platform supplement/)).toBeNull()
    }
  })

  it('requires adty.site_partner_referral.update with canonicalized rate_percent', async () => {
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-partner-789',
    })
    updateSitePartnerReferralMock.mockResolvedValueOnce({})
    renderWithQuery(<SitePartnerReferralCard site={baseSite} isRoot />)

    const rateInput = screen.getByLabelText('Update Rate (%)')
    fireEvent.change(rateInput, { target: { value: '12.50' } })
    const reasonInput = screen.getByLabelText('Reason (optional)')
    fireEvent.change(reasonInput, { target: { value: 'Contract adjustment' } })

    fireEvent.click(screen.getByRole('button', { name: 'Update Rate' }))

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.site_partner_referral.update',
          context: {
            site_id: 42,
            rate_percent: '12.5',
            reason: 'Contract adjustment',
          },
        })
      )
    })
    await waitFor(() => {
      expect(updateSitePartnerReferralMock).toHaveBeenCalledWith(
        42,
        {
          rate_percent: '12.5',
          reason: 'Contract adjustment',
        },
        'proof-partner-789'
      )
    })
  })
})
