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
import '@testing-library/jest-dom/vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { cleanup, render, screen, within } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { TeamOverviewSection } from '@/features/teams/workspace/team-overview-section'
import { api } from '@/lib/api'
import { groupQuote } from '@/lib/group-quote'
import { useAuthStore } from '@/stores/auth-store'

import { useApiKeysColumns } from '../components/api-keys-columns'
import { ApiKeysMutateDrawer } from '../components/api-keys-mutate-drawer'
import { ApiKeysProvider } from '../components/api-keys-provider'
import type { ApiKey } from '../types'

const personal: ApiKey = {
  id: 7,
  key: 'masked',
  name: 'Personal',
  group: 'vip',
  status: 1,
  created_time: 1,
  accessed_time: 1,
  expired_time: -1,
  remain_quota: 0,
  used_quota: 0,
  unlimited_quota: true,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
  auto_groups: [],
  cross_group_retry: false,
  allow_user_quota_query: false,
}
const bound = { ...personal, id: 8, team_id: 3, name: 'Team' }
const keys = [personal, bound]
const quotes = {
  success: true,
  price_scope: 'personal',
  data: { vip: { desc: 'Priority', ratio: 2.88 } },
  team_group_ratio: { vip: 4.8 },
} as const
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})
function KeyGroups() {
  const columns = useApiKeysColumns(false)
  const table = useReactTable({
    data: keys,
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <>
      {table.getRowModel().rows.map((row) => {
        const cell = row
          .getAllCells()
          .find((item) => item.column.id === 'group')
        if (!cell) throw new Error('Group column is missing')
        return (
          <div key={row.id} data-testid={row.original.name}>
            {flexRender(cell.column.columnDef.cell, cell.getContext())}
          </div>
        )
      })}
    </>
  )
}
async function openQuotes(children: React.ReactNode) {
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  vi.stubGlobal('matchMedia', () =>
    Object.assign(new EventTarget(), { matches: false })
  )
  useAuthStore.getState().auth.setUser({ id: 1, username: 'quotes', role: 1 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data:
      url === '/api/user/self/groups'
        ? quotes
        : { success: true, data: url === '/api/token/8' ? bound : [] },
  }))
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ApiKeysProvider>{children}</ApiKeysProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}
afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset('complete')
})
it('uses the payer of each key and shows the team default separately from effective group prices', async () => {
  await openQuotes(
    <>
      <KeyGroups />
      <TeamOverviewSection
        team={{
          team_id: 3,
          name: 'Alpha',
          status: 'active',
          role: 'leader',
          shared_quota: 123,
          discount: '0.8',
        }}
        isActive
      />
    </>
  )
  expect(
    await within(screen.getByTestId('Personal')).findByText('2.88x')
  ).toBeVisible()
  expect(within(screen.getByTestId('Team')).getByText('4.8x')).toBeVisible()
  expect(screen.getByText('Default team discount')).toBeVisible()
  expect(
    screen.getByText('Effective multipliers for team keys').parentElement
  ).toHaveTextContent('4.8x')
})
it('uses the freshly loaded team binding when editing a key', async () => {
  await openQuotes(
    <ApiKeysMutateDrawer
      open
      onOpenChange={vi.fn()}
      currentRow={{ ...personal, id: 8 }}
    />
  )
  expect(await screen.findByText('4.8x')).toBeInTheDocument()
  expect(screen.queryByText('2.88x')).toBeNull()
})
it('uses only team quotes for employees, preserves zero, and never substitutes a personal quote for missing team pricing', () => {
  expect(groupQuote({ ...quotes, price_scope: 'team' }, 'vip', true)).toBe(2.88)
  expect(
    groupQuote({ ...quotes, team_group_ratio: { vip: 0 } }, 'vip', true)
  ).toBe(0)
  expect(
    groupQuote(
      { ...quotes, team_group_ratio: undefined, team_price_unavailable: true },
      'vip',
      true
    )
  ).toBeUndefined()
  expect(groupQuote(quotes, 'vip', false)).toBe(2.88)
})
