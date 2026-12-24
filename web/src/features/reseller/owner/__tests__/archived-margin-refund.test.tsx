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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { AxiosError, AxiosHeaders } from 'axios'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  createSiteMarginRefund,
  createSiteWithdrawal,
  getArchivedOwnerWallets,
  getArchivedSites,
  getArchivedWebsiteDomains,
  getOwnerEarnings,
  getOwnerWalletLedger,
  getSiteMarginRefunds,
  getSiteWithdrawalQuote,
  getSiteWithdrawals,
  getSiteWithdrawRules,
  siteOwnerKeys,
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
    getSiteWithdrawalQuote: vi.fn(),
    getSiteWithdrawals: vi.fn().mockResolvedValue({ items: [], total: 0 }),
    createSiteWithdrawal: vi.fn(),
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

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  Link: (props: { children?: ReactNode; to: string }) => (
    <a href={props.to}>{props.children}</a>
  ),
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
  render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
  return client
}

describe('ArchivedAccountsPanel margin refund idempotency and quote_changed refresh', () => {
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
        maturing_usd: '18.75',
        next_unlock_at: 1_900_000_000,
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
      networks: ['TRC20', 'BEP20'],
      usdt_network_fees: { TRC20: '1' },
      methods: ['usdt'],
    })
    vi.mocked(getSiteMarginRefunds).mockResolvedValue({
      items: [],
      total: 0,
    })
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    useAuthStore.getState().auth.reset()
  })

  it('shows settled spread awaiting release separately from withdrawable earnings', async () => {
    renderWithQuery(<ArchivedAccountsPanel />)
    expect(await screen.findByText('Settled, awaiting release')).toBeTruthy()
    expect(screen.getByText(/18\.75/)).toBeTruthy()
  })

  it('shows only enabled networks and recalculates the full USDT payout for a free chain', async () => {
    renderWithQuery(<ArchivedAccountsPanel />)
    const quote = await screen.findByText(/^Withdrawal fee/)
    expect(quote.textContent).toBe(
      'Withdrawal fee 1 USDT · Payout amount 499 USDT'
    )
    const select = screen.getByLabelText('USDT network')
    expect(
      Array.from((select as HTMLSelectElement).options, (item) => item.value)
    ).toEqual(['TRC20', 'BEP20'])
    fireEvent.change(select, { target: { value: 'BEP20' } })
    expect(await screen.findByText('500 USDT')).toBeTruthy()
  })

  it.each([
    ['6', 'The amount must be larger than the withdrawal fee'],
    ['5', 'The amount must be larger than the withdrawal fee'],
  ])(
    'explains a blocked full refund with fee %s and offers a payable chain',
    async (fee, reason) => {
      vi.mocked(getArchivedOwnerWallets).mockResolvedValue([
        { id: 702, kind: 'margin', balance: '5', frozen_usd: '0' },
      ])
      vi.mocked(getSiteWithdrawRules).mockResolvedValue({
        configured: true,
        min_usd: '10',
        networks: ['TRC20', 'BEP20'],
        usdt_network_fees: { TRC20: fee, BEP20: '' },
        methods: ['usdt'],
      })
      renderWithQuery(<ArchivedAccountsPanel />)
      const select = await screen.findByLabelText('USDT network')
      expect(screen.getByText(/^Withdrawal fee/).textContent).toContain(
        `${fee} USDT`
      )
      expect(screen.getByText(reason)).toBeTruthy()
      expect(
        screen.getByText('Choose a network with a lower fee.')
      ).toBeTruthy()
      expect(screen.getByRole<HTMLInputElement>('checkbox').disabled).toBe(true)
      fireEvent.change(select, { target: { value: 'BEP20' } })
      expect(await screen.findByText('5 USDT')).toBeTruthy()
      expect(screen.queryByText(reason)).toBeNull()
      expect(
        screen.queryByText('Choose a network with a lower fee.')
      ).toBeNull()
    }
  )

  it.each([
    ['10.00000004', '0.1', '9.900001'],
    ['4.99999999', '4.99999998', '0.000001'],
  ])(
    'rounds the payout of a full refund of %s with fee %s up to %s so the owner is never short-paid',
    async (balance, fee, payout) => {
      vi.mocked(getArchivedOwnerWallets).mockResolvedValue([
        { id: 702, kind: 'margin', balance, frozen_usd: '0' },
      ])
      vi.mocked(getSiteWithdrawRules).mockResolvedValue({
        configured: true,
        min_usd: '10',
        networks: ['TRC20'],
        usdt_network_fees: { TRC20: fee },
        methods: ['usdt'],
      })
      renderWithQuery(<ArchivedAccountsPanel />)
      expect(await screen.findByText(`${payout} USDT`)).toBeTruthy()
      expect(screen.queryByText('The payout amount is too small')).toBeNull()
    }
  )

  it.each(['earnings', 'margin'] as const)(
    'explains why only a pending %s payout without an open attempt can be canceled',
    async (kind) => {
      const pending = {
        id: 51,
        amount_usd: '100',
        fee_usd: '1',
        method: 'usdt',
        network: 'TRC20',
        status: 'pending',
        rate: '1',
        payout_amount: '99',
        payout_currency: 'USDT',
      }
      const page = {
        items: [pending, { ...pending, id: 52, attempt_open: true }],
        total: 2,
      }
      if (kind === 'margin') {
        vi.mocked(getSiteMarginRefunds).mockResolvedValueOnce(page)
        renderWithQuery(<ArchivedAccountsPanel />)
      } else {
        const { WithdrawalPanel } = await vi.importActual<
          typeof import('../components/withdrawal-panel')
        >('../components/withdrawal-panel')
        vi.mocked(getSiteWithdrawals).mockResolvedValueOnce(page)
        renderWithQuery(<WithdrawalPanel activeSiteId={7} />)
      }

      const verifying = await screen.findByRole('row', {
        name: /Payout under verification\. Cancellation is temporarily unavailable\./,
      })
      expect(
        within(verifying).queryByRole('button', { name: 'Cancel' })
      ).toBeNull()
      const ordinary = screen.getByRole('row', { name: /Pending review/ })
      expect(
        within(ordinary).getByRole('button', { name: 'Cancel' })
      ).toBeTruthy()
    }
  )

  it('quotes ordinary withdrawals at six decimals and shows original eight-decimal orders', async () => {
    const { WithdrawalPanel } = await vi.importActual<
      typeof import('../components/withdrawal-panel')
    >('../components/withdrawal-panel')
    vi.mocked(getSiteWithdrawals).mockResolvedValueOnce({
      items: [
        {
          id: 51,
          amount_usd: '10.12345678',
          fee_usd: '1.01',
          method: 'usdt',
          network: 'TRC20',
          status: 'paid',
          rate: '1',
          payout_amount: '9.113457',
          payout_currency: 'USDT',
        },
      ],
      total: 1,
    })
    vi.mocked(getSiteWithdrawalQuote).mockResolvedValue({
      network: 'TRC20',
      payout_amount: '9.123456',
      fee_usd: '1',
    })
    renderWithQuery(<WithdrawalPanel siteId={7} />)
    const amount = await screen.findByLabelText('Amount USD')
    expect(await screen.findByText('10.12345678 USD')).toBeTruthy()
    expect(screen.getByText('9.113457 USDT')).toBeTruthy()

    fireEvent.change(amount, { target: { value: '10.12345678' } })
    expect(amount.getAttribute('aria-invalid')).toBe('true')
    expect(getSiteWithdrawalQuote).not.toHaveBeenCalled()
    fireEvent.change(amount, { target: { value: '10.123456' } })
    await waitFor(() =>
      expect(getSiteWithdrawalQuote).toHaveBeenCalledWith(
        '10.123456',
        'usdt',
        'TRC20',
        7
      )
    )
  })

  it('quotes a full archived balance below the minimum at its original precision', async () => {
    const { WithdrawalPanel } = await vi.importActual<
      typeof import('../components/withdrawal-panel')
    >('../components/withdrawal-panel')
    vi.mocked(getOwnerEarnings).mockResolvedValue({
      balances: {
        pending_usd: '0',
        maturing_usd: '0',
        operating_available_usd: '2.00000001',
        available_usd: '2.00000001',
        skipped_usd: '0',
        next_unlock_at: 0,
        frozen_usd: '0',
        withdrawn_usd: '0',
        requires_review: false,
      },
      page: { items: [], total: 0, page: 1, page_size: 20 },
    })
    const finalQuote = {
      network: 'TRC20',
      payout_amount: '1.000001',
      fee_usd: '1',
      final: true,
      platform_supplement_usd: '0.00000099',
    }
    vi.mocked(getSiteWithdrawalQuote).mockResolvedValue(finalQuote)
    renderWithQuery(<WithdrawalPanel siteId={7} />)
    const amount = await screen.findByLabelText('Amount USD')
    expect(
      screen.getByText(
        'After the site is closed, the full remaining earnings balance may be withdrawn below the minimum if the payout after fees is positive.'
      )
    ).toBeTruthy()
    fireEvent.change(amount, { target: { value: '2.00000001' } })
    await waitFor(() =>
      expect(getSiteWithdrawalQuote).toHaveBeenCalledWith(
        '2.00000001',
        'usdt',
        'TRC20',
        7
      )
    )
    expect(await screen.findByText('1.000001 USDT')).toBeTruthy()
    expect(screen.getByText('Final earnings clearance')).toBeTruthy()
  })

  it('invalidates an earnings withdrawal address and pending proof when the chosen chain is disabled', async () => {
    const { WithdrawalPanel } = await vi.importActual<
      typeof import('../components/withdrawal-panel')
    >('../components/withdrawal-panel')
    const rules = {
      configured: true,
      min_usd: '1',
      networks: ['BEP20', 'POLYGON'],
      usdt_network_fees: {},
      methods: ['usdt'],
    }
    vi.mocked(getSiteWithdrawRules).mockResolvedValue(rules)
    vi.mocked(getSiteWithdrawalQuote).mockImplementation(
      async (amount, _method, network) => ({
        network,
        payout_amount: amount,
        fee_usd: '0',
      })
    )
    const client = renderWithQuery(<WithdrawalPanel siteId={7} />)
    const select = await screen.findByLabelText<HTMLSelectElement>('Network')
    const address = screen.getByLabelText<HTMLInputElement>('USDT address')
    const confirm = screen.getByRole<HTMLInputElement>('checkbox')
    fireEvent.change(screen.getByLabelText('Amount USD'), {
      target: { value: '5' },
    })
    fireEvent.change(address, {
      target: { value: '0x1234567890abcdef1234567890abcdef12345678' },
    })
    await screen.findByText('5 USDT')
    fireEvent.click(confirm)
    expect(confirm.checked).toBe(true)
    let finishVerification!: (token: string) => void
    verifyMock.mockReturnValueOnce(
      new Promise<string>((resolve) => {
        finishVerification = resolve
      })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Submit withdrawal' }))
    await waitFor(() => expect(verifyMock).toHaveBeenCalledOnce())
    vi.mocked(getSiteWithdrawRules).mockResolvedValue({
      ...rules,
      networks: ['POLYGON'],
    })
    await act(async () => {
      await client.invalidateQueries({
        queryKey: siteOwnerKeys.list('withdraw-rules', { siteId: 7 }),
      })
    })
    await waitFor(() => expect(select.value).toBe(''))
    expect(address.value).toBe('')
    expect(confirm.checked).toBe(false)
    await act(async () => finishVerification('outdated-proof'))
    expect(createSiteWithdrawal).not.toHaveBeenCalled()
    fireEvent.change(select, { target: { value: 'POLYGON' } })
    await screen.findByText('5 USDT')
    expect(confirm.disabled).toBe(true)
    expect(
      screen.getByRole<HTMLButtonElement>('button', {
        name: 'Submit withdrawal',
      }).disabled
    ).toBe(true)
  })

  it('caches draft idempotency key across retries, rotates on 409, and refreshes rules on quote_changed', async () => {
    const validTrc20 = 'TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE'
    renderWithQuery(<ArchivedAccountsPanel />)

    const addressInput = await screen.findByLabelText('USDT address')
    expect(getOwnerWalletLedger).toHaveBeenCalledWith('', 1, 20, 7)
    expect(
      await screen.findByText('Post-close arbitration deduction')
    ).toBeTruthy()
    fireEvent.change(addressInput, { target: { value: validTrc20 } })
    const confirm = screen.getByRole('checkbox')
    fireEvent.click(confirm)
    const submitBtn = screen.getByRole('button', {
      name: 'Request full USDT margin refund',
    })

    expect(await screen.findByText('499 USDT')).toBeTruthy()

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

    // 3. After 409, key rotates; server responds with quote_changed -> rules refetched & key rotates again
    const rulesCallsBefore = vi.mocked(getSiteWithdrawRules).mock.calls.length
    vi.mocked(getArchivedOwnerWallets).mockResolvedValueOnce([
      { id: 702, kind: 'margin', balance: '510', frozen_usd: '0' },
    ])
    vi.mocked(getSiteWithdrawRules).mockResolvedValueOnce({
      configured: true,
      min_usd: '10',
      networks: ['TRC20'],
      usdt_network_fees: { TRC20: '2' },
      methods: ['usdt'],
    })
    verifyMock.mockResolvedValueOnce('proof-2')
    vi.mocked(createSiteMarginRefund).mockRejectedValueOnce(
      createServerError({
        success: false,
        code: 'quote_changed',
        message: 'Withdrawal quote changed. Confirm the updated amount.',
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

    // Confirm the revised fee and payout with a fresh idempotency key.
    await screen.findByText('508 USDT')
    expect((submitBtn as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(confirm)
    verifyMock.mockResolvedValueOnce('proof-3')
    vi.mocked(createSiteMarginRefund).mockResolvedValueOnce({
      id: 99,
    } as never)
    fireEvent.click(submitBtn)
    await waitFor(() => expect(createSiteMarginRefund).toHaveBeenCalledTimes(3))
    const finalCall = vi.mocked(createSiteMarginRefund).mock.calls[2][0]
    expect(finalCall.expected_fee).toBe('2')
    expect(finalCall.expected_payout).toBe('508')
    expect(verifyMock.mock.calls.at(-1)?.[2].expected_payout).toBe('508')
    expect(finalCall.idempotencyKey).not.toBe(key2)
  })

  it('drops the recipient and requires a new selection when its EVM network is disabled', async () => {
    const rules = {
      configured: true,
      min_usd: '10',
      networks: ['BEP20', 'XLAYER'],
      usdt_network_fees: {},
      methods: ['usdt'],
    }
    vi.mocked(getSiteWithdrawRules).mockResolvedValue(rules)
    const client = renderWithQuery(<ArchivedAccountsPanel />)
    const select =
      await screen.findByLabelText<HTMLSelectElement>('USDT network')
    fireEvent.change(select, { target: { value: 'BEP20' } })
    const address = screen.getByLabelText<HTMLInputElement>('USDT address')
    fireEvent.change(address, {
      target: { value: '0x1234567890abcdef1234567890abcdef12345678' },
    })
    fireEvent.click(screen.getByRole('checkbox'))
    let finishVerification!: (token: string) => void
    const proof = new Promise<string>((resolve) => {
      finishVerification = resolve
    })
    verifyMock.mockReturnValueOnce(proof)
    fireEvent.click(
      screen.getByRole('button', { name: 'Request full USDT margin refund' })
    )
    await waitFor(() => expect(verifyMock).toHaveBeenCalledOnce())
    vi.mocked(getSiteWithdrawRules).mockResolvedValue({
      ...rules,
      networks: ['XLAYER'],
    })
    await act(async () => {
      await client.invalidateQueries({
        queryKey: siteOwnerKeys.list('withdraw-rules', { siteId: 7 }),
      })
    })
    await waitFor(() => expect(select.value).toBe(''))
    expect(address.value).toBe('')
    await act(async () => {
      finishVerification('obsolete-proof')
      await proof
    })
    expect(createSiteMarginRefund).not.toHaveBeenCalled()
    fireEvent.change(select, { target: { value: 'XLAYER' } })
    expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(
      false
    )
  })

  it('waits for pending gift reservations even when no margin is frozen', async () => {
    vi.mocked(getArchivedOwnerWallets).mockResolvedValue([
      {
        id: 702,
        kind: 'margin',
        balance: '500',
        frozen_usd: '0',
        pending_gift_reserve: true,
      },
    ] as never)
    renderWithQuery(<ArchivedAccountsPanel />)
    await screen.findByText(
      'Wait for pending top-up gift reservations to clear before requesting a full margin refund.'
    )
    expect(
      screen.queryByRole('button', { name: 'Request full USDT margin refund' })
    ).toBeNull()
  })

  it('waits for a wallet refresh at the last spread release before accepting the refund', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const now = new Date('2026-12-04T12:00:00Z')
    vi.setSystemTime(now)
    const wallet = { id: 702, kind: 'margin', balance: '500', frozen_usd: '0' }
    vi.mocked(getArchivedOwnerWallets)
      .mockResolvedValueOnce([
        { ...wallet, full_refund_available_at: now.getTime() / 1000 + 60 },
      ] as never)
      .mockResolvedValue([wallet])
    renderWithQuery(<ArchivedAccountsPanel />)
    await screen.findByText('Full margin refund available after {{time}}.')
    expect(
      screen.queryByRole('button', { name: 'Request full USDT margin refund' })
    ).toBeNull()
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    await screen.findByRole('button', {
      name: 'Request full USDT margin refund',
    })
    expect(getArchivedOwnerWallets).toHaveBeenCalledTimes(2)
    expect(verifyMock).not.toHaveBeenCalled()
  })
})
