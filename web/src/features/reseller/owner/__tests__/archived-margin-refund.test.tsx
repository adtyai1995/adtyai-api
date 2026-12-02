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

import { ROLE } from '@/lib/roles'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  createSiteMarginRefund,
  getArchivedOwnerWallets,
  getArchivedSites,
  getArchivedWebsiteDomains,
  getOwnerEarnings,
  getOwnerWalletLedger,
  getSiteMarginRefunds,
  getSiteWithdrawRules,
} from '../api'
import { ArchivedAccountsPanel } from '../components/archived-accounts-panel'

const verifyMock = vi.fn()

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getArchivedSites: vi.fn(),
    getArchivedWebsiteDomains: vi.fn(),
    getOwnerEarnings: vi.fn(),
    getOwnerWalletLedger: vi.fn(),
    getArchivedOwnerWallets: vi.fn(),
    getSiteWithdrawRules: vi.fn(),
    getSiteMarginRefunds: vi.fn(),
    createSiteMarginRefund: vi.fn(),
    cancelSiteMarginRefund: vi.fn(),
  }
})

vi.mock('../components/owner-verification-context', () => ({
  useOwnerVerification: () => ({
    verify: (...args: unknown[]) => verifyMock(...args),
  }),
}))

vi.mock('../components/withdrawal-panel', () => ({
  WithdrawalPanel: () => null,
}))

vi.mock('../components/settlement-sheet-panel', () => ({
  SettlementSheetPanel: () => null,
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

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

describe('ArchivedAccountsPanel margin refund idempotency and rate_changed refresh', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useAuthStore.setState((prev) => ({
      ...prev,
      auth: {
        ...prev.auth,
        accessToken: 'owner-token',
        user: {
          id: 88,
          username: 'archived_owner',
          display_name: 'Owner',
          role: ROLE.USER,
          status: 1,
        } as never,
      },
    }))
    vi.mocked(getArchivedSites).mockResolvedValue([
      {
        id: 7,
        subdomain: 'closed-s7',
        root_domain: 'example.com',
        status: 'closed',
      } as never,
    ])
    vi.mocked(getArchivedWebsiteDomains).mockResolvedValue([])
    vi.mocked(getOwnerEarnings).mockResolvedValue({
      balances: {
        pending_usd: '0',
        available_usd: '0',
        frozen_usd: '0',
        withdrawn_usd: '0',
        requires_review: false,
      },
      page: { items: [], total: 0, page: 1, page_size: 20 },
    } as never)
    vi.mocked(getOwnerWalletLedger).mockResolvedValue({
      items: [
        {
          id: 91,
          site_id: 7,
          wallet_id: 702,
          wallet_kind: 'margin',
          delta: '-15.00',
          hold_delta: '0',
          balance_before: '515.00',
          balance_after: '500.00',
          type: 'margin_root_debit',
          ref_type: 'root_margin_debit',
          ref_id: 'arch-debit-1',
          reason: 'Post-close arbitration deduction',
          operator_id: 1,
          allow_overdraft: false,
          created_at: 1_700_000_500,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
    })
    vi.mocked(getArchivedOwnerWallets).mockResolvedValue([
      {
        kind: 'margin',
        balance: '500',
        frozen_usd: '0',
        excess_frozen_usd: '0',
      } as never,
    ])
    vi.mocked(getSiteWithdrawRules).mockResolvedValue({
      configured: true,
      min_usd: '10',
      fee_usd: '1',
      usdt_usd_rate: '1.00',
      methods: ['usdt'],
    })
    vi.mocked(getSiteMarginRefunds).mockResolvedValue({
      items: [],
      total: 0,
    })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
  })

  it('caches draft idempotency key across retries, rotates on 409, and refreshes rules on rate_changed', async () => {
    const validTrc20 = 'TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE'
    renderWithQuery(<ArchivedAccountsPanel />)

    const addressInput = await screen.findByLabelText('USDT address')
    expect(getOwnerWalletLedger).toHaveBeenCalledWith('', 1, 20, 7)
    expect(
      await screen.findByText('Post-close arbitration deduction')
    ).toBeTruthy()
    fireEvent.change(addressInput, { target: { value: validTrc20 } })
    const submitBtn = screen.getByRole('button', {
      name: 'Request full USDT margin refund',
    })

    // 1. User cancels verification -> retrying with same inputs must reuse idempotency key
    verifyMock.mockResolvedValueOnce(null)
    fireEvent.click(submitBtn)
    await waitFor(() => expect(verifyMock).toHaveBeenCalledTimes(1))
    const key1 = (verifyMock.mock.calls[0][2] as { idempotency_key: string })
      .idempotency_key
    expect(key1).toMatch(/^margin-refund-/)

    // 2. Retry triggers HTTP 409 -> same key sent, then rotated for next attempt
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
    verifyMock.mockResolvedValueOnce('proof-1')
    vi.mocked(createSiteMarginRefund).mockRejectedValueOnce(conflictErr)
    fireEvent.click(submitBtn)
    await waitFor(() => expect(createSiteMarginRefund).toHaveBeenCalledTimes(1))
    expect(
      vi.mocked(createSiteMarginRefund).mock.calls[0][0].idempotencyKey
    ).toBe(key1)

    // 3. After 409, key rotates; server responds with rate_changed -> rules refetched & key rotates again
    const rulesCallsBefore = vi.mocked(getSiteWithdrawRules).mock.calls.length
    vi.mocked(getSiteWithdrawRules).mockResolvedValueOnce({
      configured: true,
      min_usd: '10',
      fee_usd: '1',
      usdt_usd_rate: '0.99',
      methods: ['usdt'],
    })
    verifyMock.mockResolvedValueOnce('proof-2')
    vi.mocked(createSiteMarginRefund).mockRejectedValueOnce(
      createServerError({
        success: false,
        code: 'rate_changed',
        message: 'The exchange rate has changed. Confirm the new amount',
      })
    )
    fireEvent.click(submitBtn)
    await waitFor(() => expect(createSiteMarginRefund).toHaveBeenCalledTimes(2))
    const key2 = vi.mocked(createSiteMarginRefund).mock.calls[1][0]
      .idempotencyKey
    expect(key2).not.toBe(key1)

    await waitFor(() =>
      expect(getSiteWithdrawRules).toHaveBeenCalledTimes(rulesCallsBefore + 1)
    )

    // 4. Submit again after rate refresh -> uses new rate 0.99 and a fresh idempotency key
    verifyMock.mockResolvedValueOnce('proof-3')
    vi.mocked(createSiteMarginRefund).mockResolvedValueOnce({ id: 99 } as never)
    fireEvent.click(submitBtn)
    await waitFor(() => expect(createSiteMarginRefund).toHaveBeenCalledTimes(3))
    const finalCall = vi.mocked(createSiteMarginRefund).mock.calls[2][0]
    expect(finalCall.expected_rate).toBe('0.99')
    expect(finalCall.idempotencyKey).not.toBe(key2)
  })
})
