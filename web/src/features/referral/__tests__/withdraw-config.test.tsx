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
} from '@testing-library/react'
import i18next from 'i18next'
import type { ReactNode } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { AdminReferral } from '@/features/referral/admin'
import { adminReferralKeys } from '@/features/referral/admin/api'
import { WithdrawalPanel } from '@/features/referral/admin/components/withdrawal-panel'
import { payoutText } from '@/features/referral/admin/lib/payout'
import {
  canonicalWithdrawMethods,
  canonicalWithdrawNetworks,
  changedNetworkFees,
} from '@/features/referral/admin/lib/settings'
import { SiteCommissionPanel } from '@/features/referral/member/site-commission-panel'
import { SiteInviteWithdrawPanel } from '@/features/referral/member/site-invite-withdraw-panel'
import { CommissionWithdrawalPanel } from '@/features/referral/shared/commission-withdrawal-panel'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { formatUsdtAmount, usdtNetAmount } from '@/lib/withdrawal-shared'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import { WithdrawDrawer } from '../components/withdraw-drawer'
import {
  clearSiteInviteCookie,
  ensureDeviceCookie,
  readSiteInviteCookie,
  storeSiteInviteCookie,
} from '../lib/click'
import {
  availableUsdtNetworks,
  availableWithdrawalTargets,
  withdrawTargetAvailable,
} from '../lib/labels'
import type { ReferralProfile } from '../types'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...actual,
    api: {
      get: vi.fn(),
      post: vi.fn(),
      put: vi.fn(),
      delete: vi.fn(),
    },
  }
})

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    info: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
}))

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
        {props.description && <p>{props.description}</p>}
        {props.children}
        {props.footer}
      </div>
    ) : null,
}))

vi.mock('@/components/ui/sheet', () => ({
  Sheet: (props: { open?: boolean; children?: ReactNode }) =>
    props.open ? <div>{props.children}</div> : null,
  SheetContent: (props: { children?: ReactNode }) => (
    <div>{props.children}</div>
  ),
  SheetHeader: (props: { children?: ReactNode }) => <div>{props.children}</div>,
  SheetTitle: (props: { children?: ReactNode }) => <h2>{props.children}</h2>,
  SheetDescription: (props: { children?: ReactNode }) => (
    <p>{props.children}</p>
  ),
}))

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: (props: {
    open?: boolean
    title?: ReactNode
    desc?: ReactNode
    handleConfirm?: () => void
  }) =>
    props.open ? (
      <div role='dialog'>
        <h3>{props.title}</h3>
        <div>{props.desc}</div>
        <button type='button' onClick={props.handleConfirm}>
          Confirm
        </button>
      </div>
    ) : null,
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

function makeProfile(
  overrides: Partial<ReferralProfile> = {}
): ReferralProfile {
  return {
    affiliate: {
      id: 1,
      user_id: 10,
      invite_code: 'ABC12345',
      status: 'approved',
      rate_override: null,
      acquisition_enabled: true,
      settlement_enabled: true,
      withdrawal_enabled: true,
      risk_reason: '',
      risk_note: '',
      site_owner_since: 0,
      created_at: 1700000000,
    },
    account: {
      pending_amount: 0,
      available_amount: 100,
      frozen_amount: 0,
      withdrawn_amount: 0,
    },
    rate: '10',
    freeze_days: 7,
    min_withdraw_usd: 10,
    usdt_withdraw_fee: 1,
    withdraw_methods: ['usdt', 'alipay'],
    withdraw_usdt_networks: ['TRC20', 'POLYGON'],
    cancel_window_minutes: 30,
    cny_rate: '7.2',
    cny_rate_updated_at: 1700000000,
    enabled: true,
    site_owner: false,
    funnel: { clicks: 0, signups: 0, paying: 0, earned: '0.00' },
    ...overrides,
  }
}

function createClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
}

const siteCommission = {
  site_id: 3,
  id: 1,
  trade_no: 'T-1',
  status: 'available',
  amount_usd: '50.00000003',
  rate: '0.1',
  clawed_usd: '0',
  converted_usd: '0',
  withdrawn_usd: '0',
  frozen_usd: '0',
  withdrawable_usd: '50.00000003',
  available_at: 1000,
}

describe('referral withdraw config helpers (R-36 #1)', () => {
  const initialAuth = useAuthStore.getState().auth
  beforeEach(() => {
    localStorage.clear()
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { id: 0 } },
    })
    useAuthStore.setState({
      auth: { ...initialAuth, user: { id: 10 } as AuthUser },
    })
  })
  afterEach(() => {
    useAuthStore.setState({ auth: initialAuth })
    localStorage.clear()
    cleanup()
    vi.clearAllMocks()
  })

  it('keeps a refreshed price on an untouched chain when saving a fee edit', () => {
    const initial = { TRC20: '1', BEP20: '2' }
    const draft = { ...initial, TRC20: '' }
    const refreshed = { ...initial, BEP20: '5' }
    const merged = { ...refreshed, ...changedNetworkFees(draft, initial) }
    expect(merged).toEqual({ TRC20: '', BEP20: '5' })
    expect(changedNetworkFees(merged, refreshed)).toEqual({ TRC20: '' })
  })

  it('normalizes canonical methods and networks and rejects wechat', () => {
    expect(canonicalWithdrawMethods(['alipay', 'USDT', 'wechat'])).toEqual([
      'usdt',
      'alipay',
    ])
    expect(canonicalWithdrawNetworks(['XLAYER', 'trc20', 'ERC20'])).toEqual([
      'TRC20',
      'XLAYER',
    ])
    expect(availableUsdtNetworks(['POLYGON', 'TRC20'])).toEqual([
      'TRC20',
      'POLYGON',
    ])
  })

  it('computes dynamic main-site targets based on enabled methods and chains', () => {
    const both = makeProfile()
    expect(withdrawTargetAvailable(both, 'wechat')).toBe(false)
    expect(availableWithdrawalTargets(both)).toEqual([
      'balance',
      'usdt',
      'alipay',
    ])

    const usdtOnly = makeProfile({
      withdraw_methods: ['usdt'],
      cny_rate: '',
      withdraw_usdt_networks: ['TRC20'],
    })
    expect(availableWithdrawalTargets(usdtOnly)).toEqual(['balance', 'usdt'])

    const alipayOnly = makeProfile({
      withdraw_methods: ['alipay'],
      usdt_withdraw_fee: null,
      withdraw_usdt_networks: [],
    })
    expect(availableWithdrawalTargets(alipayOnly)).toEqual([
      'balance',
      'alipay',
    ])

    const noneEnabled = makeProfile({
      withdraw_methods: [],
      withdraw_usdt_networks: [],
    })
    expect(availableWithdrawalTargets(noneEnabled)).toEqual(['balance'])

    const usdtNoChains = makeProfile({
      withdraw_methods: ['usdt'],
      withdraw_usdt_networks: [],
    })
    expect(availableWithdrawalTargets(usdtNoChains)).toEqual(['balance'])
  })

  it('offers an independent employee external payout without personal balance conversion', () => {
    useAuthStore.getState().auth.setUser({
      id: 10,
      role: 1,
      username: 'employee',
      is_team_employee: true,
    })
    render(
      <QueryClientProvider client={createClient()}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={makeProfile()}
          onRefreshProfile={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )
    expect(screen.queryByRole('button', { name: 'Account balance' })).toBeNull()
    expect(
      screen.getByRole('button', { name: 'USDT' }).getAttribute('aria-pressed')
    ).toBe('true')
  })

  it('WithdrawDrawer renders only enabled methods, auto-selects single USDT chain, and supports optional Alipay QR', async () => {
    const postSpy = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { id: 42 } },
    })

    const profile = makeProfile({
      withdraw_methods: ['usdt', 'alipay'],
      withdraw_usdt_networks: ['TRC20'],
    })

    render(
      <QueryClientProvider client={createClient()}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={profile}
          onRefreshProfile={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )

    expect(screen.queryByText('WeChat Pay')).toBeNull()
    expect(screen.getByRole('button', { name: 'Account balance' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'USDT' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Alipay' })).toBeTruthy()

    // Single USDT chain auto-selects TRC20.
    fireEvent.click(screen.getByRole('button', { name: 'USDT' }))
    const netSelect = screen.getByLabelText('Network') as HTMLSelectElement
    expect(netSelect.value).toBe('TRC20')
    expect([...netSelect.options].map((o) => o.value)).toEqual(['TRC20'])

    // Alipay requires real name + account and submits without QR code.
    fireEvent.click(screen.getByRole('button', { name: 'Alipay' }))
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '20' },
    })
    fireEvent.change(screen.getByLabelText('Payee real name'), {
      target: { value: '张三' },
    })
    fireEvent.change(screen.getByLabelText('Alipay account'), {
      target: { value: '13800138000' },
    })

    const submitBtn = screen.getByRole('button', {
      name: 'Submit',
    }) as HTMLButtonElement
    expect(submitBtn.disabled).toBe(false)
    fireEvent.click(submitBtn)
    fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }))

    await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
    expect(postSpy.mock.calls[0][0]).toBe('/api/user/referral/withdrawals')
    expect(postSpy.mock.calls[0][1]).toMatchObject({
      amount: '20.00',
      account_type: 'alipay',
      account_name: '张三',
      account_no: '13800138000',
      qr_image_url: undefined,
    })
  })

  it('reconfirms a changed network fee even when the six-decimal payout stays the same', async () => {
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValueOnce({
        data: {
          success: false,
          code: 'fee_changed',
          data: { network: 'POLYGON', fee: '1.23456788', net: '18.765432' },
        },
      })
      .mockResolvedValueOnce({ data: { success: true, data: { id: 123 } } })
    const onRefreshProfile = vi.fn()
    const profile = makeProfile({
      withdraw_methods: ['usdt'],
      withdraw_usdt_networks: ['POLYGON', 'XLAYER'],
      usdt_network_fees: { POLYGON: '1.23456789', XLAYER: '0.00000050' },
    })
    render(
      <QueryClientProvider client={createClient()}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={profile}
          onRefreshProfile={onRefreshProfile}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )
    fireEvent.click(screen.getByRole('button', { name: 'USDT' }))
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '20' },
    })
    const network = screen.getByLabelText('Network')
    fireEvent.change(network, { target: { value: 'XLAYER' } })
    expect(
      screen.getByText('Network fee 0.0000005 USDT, you receive 20.00 USDT')
    ).toBeTruthy()
    fireEvent.change(network, { target: { value: 'POLYGON' } })
    fireEvent.change(screen.getByLabelText('USDT address'), {
      target: { value: '0x1234567890abcdef1234567890abcdef12345678' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
    expect(screen.getByTestId('usdt-net').textContent).toContain('1.23456789')
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(screen.getByTestId('usdt-net').textContent).toContain('1.23456788')
    )
    expect(onRefreshProfile).not.toHaveBeenCalled()
    expect(post).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post.mock.calls[0][1]).toMatchObject({
      expected_usdt_net: '18.765432',
      expected_usdt_fee: '1.23456789',
    })
    expect(post.mock.calls[1][1]).toMatchObject({
      expected_usdt_net: '18.765432',
      expected_usdt_fee: '1.23456788',
    })
    expect(
      (post.mock.calls[1][1] as { idempotency_key?: string }).idempotency_key
    ).not.toBe(
      (post.mock.calls[0][1] as { idempotency_key?: string }).idempotency_key
    )
  })

  const exampleAddress = '0x1234567890abcdef1234567890abcdef12345678'
  function fillMainUsdt() {
    fireEvent.click(screen.getByRole('button', { name: 'USDT' }))
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '20' },
    })
    fireEvent.change(screen.getByLabelText('USDT address'), {
      target: { value: exampleAddress },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
  }

  function mainDrawer(onRefreshProfile = vi.fn()) {
    const client = createClient()
    const renderDrawer = (open: boolean, network: string, fee: string) => (
      <QueryClientProvider client={client}>
        <WithdrawDrawer
          open={open}
          onRefreshProfile={onRefreshProfile}
          onOpenChange={vi.fn()}
          onDone={vi.fn()}
          profile={makeProfile({
            withdraw_methods: ['usdt'],
            withdraw_usdt_networks: [network],
            usdt_network_fees: { [network]: fee },
          })}
        />
      </QueryClientProvider>
    )
    const view = render(renderDrawer(true, 'POLYGON', '1'))
    return (open: boolean, network = 'POLYGON', fee = '1') =>
      view.rerender(renderDrawer(open, network, fee))
  }

  it.each(['switch method', 'close and reopen'])(
    'discards a delayed fee confirmation after %s',
    async (change) => {
      let respond!: (response: { data: unknown }) => void
      const post = vi.spyOn(api, 'post').mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            respond = resolve
          })
      )
      const rerender = mainDrawer()
      fillMainUsdt()
      fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
      await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
      if (change === 'switch method') {
        fireEvent.click(screen.getByRole('button', { name: 'Account balance' }))
      } else {
        rerender(false)
        rerender(true)
      }
      await act(async () =>
        respond({
          data: {
            success: false,
            code: 'fee_changed',
            data: { network: 'POLYGON', fee: '2', net: '18' },
          },
        })
      )
      expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull()
      expect(post).toHaveBeenCalledTimes(1)
    }
  )

  it('shows the updated fee without offering to confirm a zero payout', async () => {
    vi.spyOn(api, 'post').mockResolvedValueOnce({
      data: {
        success: false,
        code: 'fee_changed',
        data: { network: 'POLYGON', fee: '21', net: '0' },
      },
    })
    const refresh = vi.fn()
    const rerender = mainDrawer(refresh)
    fillMainUsdt()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await screen.findByText('The amount must be larger than the network fee')
    expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull()
    expect(
      screen.getByText('Network fee 21.00 USDT, you receive 0.00 USDT')
    ).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '25' },
    })
    expect(
      screen.getByText('Network fee 21.00 USDT, you receive 4.00 USDT')
    ).toBeTruthy()
    // The next successful profile read can already be back at the original fee.
    rerender(true, 'POLYGON', '1')
    expect(
      screen.getByText('Network fee 1.00 USDT, you receive 24.00 USDT')
    ).toBeTruthy()
    expect(refresh).toHaveBeenCalledOnce()
  })

  it('sends nothing when reservation storage is full and permits a safe retry', async () => {
    await i18next.init({ lng: 'en', resources: { en: { translation: {} } } })
    const post = vi.spyOn(api, 'post').mockResolvedValueOnce({
      data: { success: true, data: { id: 73 } },
    })
    mainDrawer()
    fillMainUsdt()
    const store = vi
      .spyOn(Storage.prototype, 'setItem')
      .mockImplementationOnce(() => {
        throw new DOMException('Storage full', 'QuotaExceededError')
      })
    try {
      fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
      await waitFor(() =>
        expect(toast.error).toHaveBeenCalledWith(
          'This withdrawal attempt was not sent. Enable browser storage or free up space, then retry.'
        )
      )
      expect(post).not.toHaveBeenCalled()
      expect(
        screen.queryByRole('button', { name: 'Check previous request' })
      ).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
      fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
      await waitFor(() => expect(post).toHaveBeenCalledOnce())
      expect(api.get).not.toHaveBeenCalled()
    } finally {
      store.mockRestore()
    }
  })

  it('clears the main-site address and confirmation when the selected chain is replaced', () => {
    const rerender = mainDrawer()
    fillMainUsdt()
    expect(screen.getByRole('button', { name: 'Confirm' })).toBeTruthy()
    rerender(true, 'BEP20')
    expect(
      (screen.getByLabelText('USDT address') as HTMLInputElement).value
    ).toBe('')
    expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull()
  })

  it('recovers the original withdrawal after a lost response and fee refresh', async () => {
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('Connection lost'))
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: true, data: { id: 70 } } })
    const profile = makeProfile({
      withdraw_methods: ['usdt'],
      withdraw_usdt_networks: ['POLYGON'],
      usdt_network_fees: { POLYGON: '1' },
    })
    const client = createClient()
    const done = vi.fn()
    const drawer = (data: ReferralProfile) => (
      <QueryClientProvider client={client}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={data}
          onRefreshProfile={vi.fn()}
          onDone={done}
        />
      </QueryClientProvider>
    )
    const view = render(drawer(profile))
    fireEvent.click(screen.getByRole('button', { name: 'USDT' }))
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '20' },
    })
    fireEvent.change(screen.getByLabelText('USDT address'), {
      target: { value: '0x1234567890abcdef1234567890abcdef12345678' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    view.unmount()
    render(drawer({ ...profile, usdt_network_fees: { POLYGON: '2' } }))
    fireEvent.click(
      await screen.findByRole('button', { name: 'Check previous request' })
    )
    await waitFor(() => expect(done).toHaveBeenCalled())
    expect(get).toHaveBeenCalledWith(
      '/api/user/referral/withdrawals/by-key',
      expect.objectContaining({
        headers: {
          'Idempotency-Key': (
            post.mock.calls[0][1] as { idempotency_key: string }
          ).idempotency_key,
        },
      })
    )
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('revalidates the same site amount when switching from USDT to Alipay before quoting', async () => {
    vi.mocked(api.get).mockImplementation(async (url: string) => {
      const data = url.endsWith('/rules')
        ? {
            configured: true,
            min_usd: '10',
            methods: ['usdt', 'alipay'],
            usdt_networks: ['POLYGON'],
            cny_rate: '7',
          }
        : { items: [] }
      return { data: { success: true, data } }
    })
    render(
      <QueryClientProvider client={createClient()}>
        <SiteInviteWithdrawPanel rows={[siteCommission]} onChanged={vi.fn()} />
      </QueryClientProvider>
    )
    fireEvent.click(await screen.findByRole('button', { name: 'USDT' }))
    fireEvent.change(screen.getByLabelText('USDT address'), {
      target: { value: exampleAddress },
    })
    const amount = screen.getByLabelText('Amount USD')
    const submit = screen.getByRole('button', { name: 'Submit withdrawal' })
    fireEvent.change(amount, { target: { value: '20.1234567' } })
    expect(screen.getByRole('alert').textContent).toContain('6 decimal places')
    expect(amount.getAttribute('aria-invalid')).toBe('true')
    expect(submit.hasAttribute('disabled')).toBe(true)
    expect(screen.queryByText(/Payout amount/)).toBeNull()

    fireEvent.change(amount, { target: { value: '20.123456' } })
    expect(screen.getByText(/Payout amount 20.123456 USDT/)).toBeTruthy()
    expect(submit.hasAttribute('disabled')).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'Alipay' }))
    fireEvent.change(screen.getByLabelText('Payee real name'), {
      target: { value: 'Alice' },
    })
    fireEvent.change(screen.getByLabelText('Alipay account'), {
      target: { value: 'alice@example.com' },
    })
    expect(screen.getByRole('alert').textContent).toContain('2 decimal places')
    expect(submit.hasAttribute('disabled')).toBe(true)
    fireEvent.change(amount, { target: { value: '20.12' } })
    expect(submit.hasAttribute('disabled')).toBe(false)
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.change(amount, { target: { value: '20.12000000' } })
    expect(submit.hasAttribute('disabled')).toBe(false)
  })

  it.each([true, false])(
    'explains who pays before and after closure regardless of historical view (%s)',
    (legacyMode) => {
      render(
        <QueryClientProvider client={createClient()}>
          <SiteInviteWithdrawPanel
            rows={[siteCommission]}
            legacyMode={legacyMode}
            onChanged={vi.fn()}
          />
        </QueryClientProvider>
      )
      expect(
        screen.getByText(
          /site owner reviews and pays.*after it closes.*referral finance team/i
        )
      ).toBeTruthy()
    }
  )

  it.each([
    [
      'Amount',
      'Convert commission to balance',
      '/api/adty/site-commissions/1/convert',
    ],
    [
      'Amount USD',
      'Submit withdrawal',
      '/api/adty/site-commissions/withdrawals',
    ],
  ])(
    'requires whole quota units for %s without rounding historical commission',
    async (label, action, path) => {
      vi.mocked(api.get).mockImplementation(async (url: string) => ({
        data: {
          success: true,
          data: {
            items: url.endsWith('/site-commissions') ? [siteCommission] : [],
          },
        },
      }))
      vi.mocked(api.post).mockResolvedValueOnce({ data: { success: true } })
      render(
        <QueryClientProvider client={createClient()}>
          <SiteCommissionPanel legacyMode onConverted={vi.fn()} />
        </QueryClientProvider>
      )
      const amount = await screen.findByLabelText(label)
      const submit = screen.getByRole('button', { name: action })
      expect(screen.getByText('Withdrawable: $50.00000003')).toBeTruthy()
      fireEvent.change(amount, { target: { value: '50.000002' } })
      expect(screen.getByRole('alert').textContent).toBe(
        'Not enough withdrawable commission'
      )
      expect(submit.hasAttribute('disabled')).toBe(true)
      fireEvent.change(amount, { target: { value: '0.000001' } })
      expect(screen.getByRole('alert').textContent).toContain('$0.000002')
      expect(amount.getAttribute('aria-invalid')).toBe('true')
      expect(submit.hasAttribute('disabled')).toBe(true)
      fireEvent.change(amount, { target: { value: '0.000002' } })
      expect(screen.queryByRole('alert')).toBeNull()
      expect(submit.hasAttribute('disabled')).toBe(false)
      fireEvent.click(submit)
      await waitFor(() =>
        expect(api.post).toHaveBeenCalledWith(
          path,
          expect.objectContaining({ amount_usd: '0.000002' }),
          expect.anything()
        )
      )
    }
  )

  it('SiteInviteWithdrawPanel hides disabled methods, auto-selects single chain, and formats rules conditionally', async () => {
    const client = createClient()
    let releaseQuote!: () => void
    const quoteReady = new Promise<void>((resolve) => {
      releaseQuote = resolve
    })
    const get = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/adty/site-commissions/withdrawals/quote') {
        await quoteReady
        return {
          data: {
            success: true,
            data: {
              quote_id: 'polygon',
              network: 'POLYGON',
              fee_usd: '1',
              rate: '1',
              payout_amount: '19.000000',
              payout_currency: 'USDT',
            },
          },
        }
      }
      if (url === '/api/adty/site-commissions/withdrawals/rules') {
        return {
          data: {
            success: true,
            data: {
              configured: true,
              min_usd: '10',
              usdt_network_fees: { POLYGON: '1' },
              methods: ['balance', 'usdt'],
              usdt_networks: ['POLYGON'],
            },
          },
        }
      }
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 9,
                site_id: 3,
                amount_usd: '25',
                fee_usd: '0',
                net_usd: '25',
                method: 'alipay',
                network: '',
                account_no: 'alice@example.com',
                account_name: 'Alice',
                status: 'paid',
                can_cancel: false,
                cancel_deadline: 0,
                cancel_reason: '',
                payout_amount: '180.00',
                payout_currency: 'CNY',
                reject_reason: '',
              },
            ],
          },
        },
      }
    })

    render(
      <QueryClientProvider client={client}>
        <SiteInviteWithdrawPanel rows={[siteCommission]} onChanged={vi.fn()} />
      </QueryClientProvider>
    )

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'USDT' })).toBeTruthy()
    )
    // Alipay is disabled -> button must not be rendered at all.
    expect(screen.queryByRole('button', { name: 'Alipay' })).toBeNull()
    // The minimum applies across the enabled networks.
    expect(screen.getByText('Minimum 10 USD')).toBeTruthy()
    // History shows Alipay account_name + account_no cleanly.
    expect(screen.getByText(/Alice · alice@example\.com/)).toBeTruthy()

    // Single USDT chain auto-selects POLYGON.
    fireEvent.click(screen.getByRole('button', { name: 'USDT' }))
    const netSelect = screen.getByLabelText('Network') as HTMLSelectElement
    expect(netSelect.value).toBe('POLYGON')
    expect(screen.getByText('Polygon withdrawal fee: 1 USDT')).toBeTruthy()
    expect([...netSelect.options].map((o) => o.value)).toEqual(['POLYGON'])
    fireEvent.change(screen.getByLabelText('Amount USD'), {
      target: { value: '20' },
    })
    expect(screen.getByText(/Payout amount 19 USDT/)).toBeTruthy()
    fireEvent.change(screen.getByLabelText('USDT address'), {
      target: { value: '0x1234567890abcdef1234567890abcdef12345678' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit withdrawal' }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/adty/site-commissions/withdrawals/quote',
        {
          params: {
            site_id: 3,
            amount_usd: '20',
            method: 'usdt',
            network: 'POLYGON',
          },
        }
      )
    )
    await act(async () => {
      setAuthQueryData(client, ['adty-site-invite-withdraw-rules', 3], {
        min_usd: '10',
        methods: ['usdt'],
        usdt_networks: ['BEP20'],
      })
    })
    await waitFor(() => expect(netSelect.value).toBe('BEP20'))
    await act(async () => {
      releaseQuote()
    })
    expect(
      (screen.getByLabelText('USDT address') as HTMLInputElement).value
    ).toBe('')
    expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull()
  })

  it('dismisses an unpayable site quote and refreshes the selected network fee', async () => {
    let fee = '1'
    const previousQuote = {
      network: 'POLYGON',
      quote_id: 'previous',
      rate: '1',
      fee_usd: fee,
      payout_amount: '19.000000',
      payout_currency: 'USDT',
    }
    vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url.endsWith('/quote')) {
        return { data: { success: true, data: previousQuote } }
      }
      if (url.endsWith('/rules')) {
        return {
          data: {
            success: true,
            data: {
              configured: true,
              min_usd: '10',
              methods: ['usdt'],
              usdt_networks: ['POLYGON'],
              usdt_network_fees: { POLYGON: fee },
            },
          },
        }
      }
      return { data: { success: true, data: { items: [] } } }
    })
    vi.spyOn(api, 'post').mockImplementationOnce(async () => {
      fee = '21'
      return {
        data: {
          success: false,
          code: 'quote_changed',
          data: {
            ...previousQuote,
            quote_id: '',
            fee_usd: fee,
            payout_amount: '0.000000',
          },
        },
      }
    })
    render(
      <QueryClientProvider client={createClient()}>
        <SiteInviteWithdrawPanel rows={[siteCommission]} onChanged={vi.fn()} />
      </QueryClientProvider>
    )
    fireEvent.click(await screen.findByRole('button', { name: 'USDT' }))
    fireEvent.change(screen.getByLabelText('Amount USD'), {
      target: { value: '20' },
    })
    fireEvent.change(screen.getByLabelText('USDT address'), {
      target: { value: exampleAddress },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit withdrawal' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }))
    await screen.findByText(/Polygon withdrawal fee: 21 USDT/)
    expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull()
    expect(
      screen
        .getByRole('button', { name: 'Submit withdrawal' })
        .hasAttribute('disabled')
    ).toBe(true)
  })

  it('instructs the active site owner to pay offline before recording payment', async () => {
    vi.mocked(api.get).mockResolvedValueOnce({
      data: { success: true, data: { items: [], total: 0 } },
    })
    render(
      <QueryClientProvider client={createClient()}>
        <CommissionWithdrawalPanel />
      </QueryClientProvider>
    )
    await screen.findByText('No withdrawals yet')
    expect(
      screen.getByText(/pay the customer offline and record proof of payment/)
    ).toBeTruthy()
  })

  it('silently removes the cached count after a failed badge refresh but still reports overview errors', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
    const client = createAppQueryClient()
    client.setDefaultOptions({ queries: { retry: false, retryDelay: 0 } })
    client.setQueryData(
      [...adminReferralKeys.badges, { authUserId: 1 }],
      { pending_withdrawals: 2, approved_withdrawals: 3, total: 5 },
      { updatedAt: Date.now() - 20_000 }
    )
    let failOverview = false
    vi.mocked(api.get).mockImplementation(async (url: string) => {
      if (url.endsWith('/badges')) {
        return { data: { success: false, message: 'Badge unavailable' } }
      }
      if (failOverview && url.endsWith('/overview')) {
        throw new Error('Overview unavailable')
      }
      return { data: { success: true, data: { items: [], total: 0 } } }
    })
    render(
      <QueryClientProvider client={client}>
        <AdminReferral />
      </QueryClientProvider>
    )
    await screen.findByText('Referred users')
    expect(screen.getByRole('tab', { name: 'Withdrawals (5)' })).toBeTruthy()
    expect(api.get).not.toHaveBeenCalledWith('/api/user/admin/referral/badges')
    await act(() =>
      client.invalidateQueries({ queryKey: adminReferralKeys.badges })
    )
    await screen.findByRole('tab', { name: 'Withdrawals' })
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(toast.error).not.toHaveBeenCalled()

    failOverview = true
    await act(() =>
      client.invalidateQueries({ queryKey: adminReferralKeys.overview })
    )
    await screen.findByRole('button', { name: 'Retry' })
    expect(toast.error).toHaveBeenCalledWith('Overview unavailable')
  })

  it('Admin WithdrawalPanel displays Alipay name, account, QR lightbox, and Mark-as-Paid payee summary', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          page: 1,
          page_size: 20,
          total: 1,
          items: [
            {
              id: 77,
              affiliate_id: 2,
              user_id: 11,
              username: 'alice',
              amount: 20,
              fee_amount: 0,
              net_amount: 20,
              account_type: 'alipay',
              account_name: '张三',
              account_no: '13800138000',
              account_network: '',
              qr_image_url: '/api/referral-assets/qr-77.png?expires=9&sig=x',
              cny_rate: '7.2',
              cny_amount: '144.00',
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

    render(
      <QueryClientProvider client={createClient()}>
        <WithdrawalPanel canReview canPayout status='approved' />
      </QueryClientProvider>
    )

    await waitFor(() => expect(screen.getByText('张三')).toBeTruthy())
    expect(screen.getByText('13800138000')).toBeTruthy()

    // Clicking QR thumbnail opens lightbox dialog with "Open in new tab" link.
    fireEvent.click(screen.getByLabelText('Preview payment QR code'))
    expect(screen.getByRole('dialog')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Open in new tab' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))

    // Opening Mark as paid shows Alipay payee summary inside the dialog.
    fireEvent.click(screen.getByRole('button', { name: 'Mark as paid' }))
    expect(screen.getByText('Alipay payee details')).toBeTruthy()
  })

  it('resets Mark-as-Paid and Reject modal fields across different rows (R1-49)', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          page: 1,
          page_size: 20,
          total: 2,
          items: [
            {
              id: 81,
              affiliate_id: 2,
              user_id: 11,
              username: 'alice',
              amount: 20.123456,
              fee_amount: 1,
              net_amount: 19.123456,
              account_type: 'usdt',
              account_name: '',
              account_no: 'T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb',
              account_network: 'TRC20',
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
            {
              id: 82,
              affiliate_id: 3,
              user_id: 12,
              username: 'bob',
              amount: 30,
              fee_amount: 1,
              net_amount: 29,
              account_type: 'usdt',
              account_name: '',
              account_no: 'T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb',
              account_network: 'TRC20',
              qr_image_url: '',
              cny_rate: '',
              cny_amount: '',
              admin_note: '',
              payment_txn_no: '',
              payment_proof_url: '',
              status: 'approved',
              reject_reason: '',
              submitted_at: 1700000100,
              paid_at: 0,
            },
          ],
        },
      },
    })

    render(
      <QueryClientProvider client={createClient()}>
        <WithdrawalPanel canReview canPayout status='approved' />
      </QueryClientProvider>
    )

    await waitFor(() => expect(screen.getByText('19.123456 USDT')).toBeTruthy())

    const payButtons = screen.getAllByRole('button', { name: 'Mark as paid' })
    fireEvent.click(payButtons[0])
    const txnInput = screen.getByLabelText(
      'Transaction hash'
    ) as HTMLInputElement
    fireEvent.change(txnInput, { target: { value: '0xstale-hash' } })
    expect(txnInput.value).toBe('0xstale-hash')

    // Opening row #2 must clear the stale transaction hash from row #1.
    fireEvent.click(payButtons[1])
    expect(
      (screen.getByLabelText('Transaction hash') as HTMLInputElement).value
    ).toBe('')
  })

  it('preserves 6-decimal USDT precision in helpers and payoutText (R1-50)', () => {
    expect(usdtNetAmount(20.123456, 1)).toBe(19.123456)
    expect(formatUsdtAmount(19.123456)).toBe('19.123456')
    expect(formatUsdtAmount(19.5)).toBe('19.50')
    expect(formatUsdtAmount(19)).toBe('19.00')
    expect(
      payoutText(
        {
          id: 1,
          affiliate_id: 1,
          user_id: 1,
          amount: 20.123456,
          fee_amount: 1,
          net_amount: 19.123456,
          account_type: 'usdt',
          account_name: '',
          account_no: 'T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb',
          account_network: 'TRC20',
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
        '$20.123456'
      )
    ).toBe('19.123456 USDT')
  })

  it('writes adty_did cookie even on subsite documents and round-trips adty_site_invite cookie (R1-13, R1-46)', () => {
    document.documentElement.dataset.adtySite = '1'
    document.cookie = 'adty_did=; Max-Age=0; Path=/'
    clearSiteInviteCookie(document)

    ensureDeviceCookie(document)
    expect(document.cookie).toContain('adty_did=')

    storeSiteInviteCookie('SITE-CODE-99', document, 1700000123)
    expect(readSiteInviteCookie(document)).toEqual({
      code: 'SITE-CODE-99',
      capturedAt: 1700000123,
    })

    clearSiteInviteCookie(document)
    expect(readSiteInviteCookie(document)).toBeNull()
    delete document.documentElement.dataset.adtySite
  })
})
