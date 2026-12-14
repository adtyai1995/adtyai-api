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

import { api } from '@/lib/api'

import { UserLedgerDialog } from '../components/user-ledger-dialog'
import { UserQuotaCell } from '../components/user-quota-cell'

const locale = vi.hoisted(() => ({ language: 'en' }))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: locale }),
}))

afterEach(() => {
  cleanup()
  locale.language = 'en'
  vi.restoreAllMocks()
})

it.each(['en', 'zhCN', 'invalid_locale!'])(
  'shows an exact one-unit balance and regular used amount for %s',
  (language) => {
    locale.language = language
    render(<UserQuotaCell remaining={1} used={6_172_839} />)

    expect(
      screen.getByRole('button', {
        name: 'Available Balance 0.000002; Used amount 12.345678',
      })
    ).toBeTruthy()
  }
)

it('shows the signed one-unit change and exact before/after ledger balances', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: 1,
        items: [
          {
            id: 1,
            user_id: 101,
            type: 'manual_adjust',
            delta_quota: -1,
            balance_before: 6_172_839,
            balance_after: 6_172_838,
            reason: 'Balance correction',
            ref_id: 'ORD-EXACT',
            operator_id: 1,
            operator_username: 'root',
            created_at: 1_700_000_000,
          },
        ],
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UserLedgerDialog open onOpenChange={vi.fn()} userId={101} />
    </QueryClientProvider>
  )

  const row = within(
    await screen.findByRole('row', { name: /Balance correction/ })
  )
  expect(row.getByText('-$0.000002')).toBeTruthy()
  expect(row.getByText('$12.345678 → $12.345676')).toBeTruthy()
})
