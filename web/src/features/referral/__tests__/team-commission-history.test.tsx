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
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { TeamCommissionHistory } from '../components/team-commission-history'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/lib/api', () => ({ api: { get } }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
        String(params?.[name] ?? '')
      ),
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  get.mockReset()
})

it('preserves six-decimal historical commissions and withdrawal access after a team member loses acquisition', async () => {
  useAuthStore.getState().auth.setUser({
    id: 44,
    username: 'former-member',
    role: 1,
    adty_team_referral_excluded: true,
    adty_has_legacy_main_commissions: true,
  })
  get.mockImplementation(async (url: string) => {
    if (url === '/api/user/referral/history/profile') {
      return {
        data: {
          success: true,
          data: {
            enabled: false,
            affiliate: {
              status: 'approved',
              acquisition_enabled: false,
              withdrawal_enabled: true,
              invite_code: '',
            },
            account: {
              available_amount: 15,
              pending_amount: 0.000001,
              frozen_amount: 0,
              withdrawn_amount: 0,
              total_earned: 15,
            },
            withdrawable_amount: '15',
            funnel: { signups: 0, paying: 0, clicks: 0, earned: '15' },
            min_withdraw_usd: 1,
            withdraw_methods: ['balance'],
            cancel_window_minutes: 30,
          },
        },
      }
    }
    if (url === '/api/user/referral/commissions') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 1,
                affiliate_id: 1,
                invitee_user_id: 45,
                source_trade_no: 'HISTORY-1',
                base_amount: 0.123456,
                rate: 1,
                commission_amount: 0.000002,
                status: 'pending',
                settle_at: 0,
                created_at: 1_700_000_000,
              },
            ],
            total: 1,
          },
        },
      }
    }
    if (url === '/api/user/referral/withdrawals') {
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    throw new Error(url)
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <TeamCommissionHistory />
    </QueryClientProvider>
  )
  const button = await screen.findByRole('button', { name: 'Withdraw' })
  expect(button.hasAttribute('disabled')).toBe(false)
  expect(
    within(screen.getByTestId('referral-account')).getByText('$0.000001')
  ).toBeTruthy()
  expect(
    within(
      await screen.findByRole('table', { name: 'Commission details' })
    ).getByText('$0.000002')
  ).toBeTruthy()
  expect(screen.queryByTestId('referral-funnel')).toBeNull()
  expect(get.mock.calls.map((call) => call[0])).not.toContain(
    '/api/user/referral/profile'
  )
})

it('shows cash methods for an independent employee with a historical site commission', async () => {
  useAuthStore.getState().auth.setUser({
    id: 54,
    username: 'employee',
    role: 1,
    is_team_employee: true,
    adty_team_referral_excluded: true,
    adty_has_legacy_site_commissions: true,
  })
  get.mockImplementation(async (url: string) => {
    if (url === '/api/adty/site-commissions') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 9,
                site_id: 3,
                trade_no: 'old-earning',
                status: 'available',
                amount_usd: '25.00000008',
                withdrawable_usd: '25.00000008',
                converted_usd: '0',
                withdrawn_usd: '0',
                clawed_usd: '0',
                available_at: 1,
              },
            ],
          },
        },
      }
    }
    if (url.endsWith('/rules')) {
      return {
        data: {
          success: true,
          data: {
            min_usd: '1',
            methods: ['balance', 'usdt'],
            usdt_networks: ['BEP20'],
          },
        },
      }
    }
    return { data: { success: true, data: { items: [] } } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <TeamCommissionHistory />
    </QueryClientProvider>
  )
  expect(
    (await screen.findByRole('button', { name: 'USDT' })).getAttribute(
      'aria-pressed'
    )
  ).toBe('true')
  expect(screen.getByText('Withdrawable: $25.00000008')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Account balance' })).toBeNull()
  expect(
    screen.queryByRole('button', { name: 'Convert commission to balance' })
  ).toBeNull()
})
