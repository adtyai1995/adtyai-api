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
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useGroupDisplayStore } from '@/stores/adty-group-display-store'
import { useAuthStore } from '@/stores/auth-store'

import type { OwnerEarningLine } from '../api'
import { EarningsBalanceSummary } from '../components/earnings-balance-summary'
import { EarningsPanel } from '../components/earnings-panel'
import { useOwnerEarnings } from '../hooks/use-owner-earnings'
import type { OwnerEarnings } from '../types'

const localeState = vi.hoisted(() => ({ language: 'en' }))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: localeState }),
}))

const originalAdapter = api.defaults.adapter
const originalAuth = useAuthStore.getState().auth
const originalGroups = useGroupDisplayStore.getState().groups
const queryClients = new Set<QueryClient>()

type EarningLinesReply = {
  data: OwnerEarningLine[]
  total: number
  groups: string[]
}

function installEarningsTransport(
  options: {
    lines?: (request: URL) => EarningLinesReply
    summary?: (requestNumber: number) => OwnerEarnings
  } = {}
) {
  const lineRequests: URL[] = []
  const summaryRequests: URL[] = []
  api.defaults.adapter = async (config) => {
    const request = new URL(api.getUri(config), 'http://localhost')
    let response: unknown
    if (request.pathname === '/api/adty/site/earnings/lines') {
      lineRequests.push(request)
      response = {
        success: true,
        ...(options.lines?.(request) ?? { data: [], total: 0, groups: [] }),
      }
    } else if (request.pathname === '/api/adty/site/earnings') {
      summaryRequests.push(request)
      response = {
        success: true,
        data: options.summary?.(summaryRequests.length) ?? earnings(0),
      }
    } else {
      throw new Error(`Unexpected earnings request: ${request.pathname}`)
    }
    return {
      data: response,
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  return { lineRequests, summaryRequests }
}

beforeEach(() => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      accessToken: 'owner-test-token',
      user: { id: 50, username: 'owner', role: 1 },
    },
  })
  useGroupDisplayStore.getState().setGroups([
    {
      id: 'default',
      names: { en: 'Default' },
      descs: {},
      usable: true,
      visible: true,
    },
    {
      id: 'later-page',
      names: { en: 'Later page group' },
      descs: {},
      usable: true,
      visible: true,
    },
  ])
})

function earnings(nextUnlock: number): OwnerEarnings {
  return {
    balances: {
      pending_usd: '0',
      maturing_usd: nextUnlock ? '5' : '0',
      next_unlock_at: nextUnlock,
      skipped_usd: '0',
      available_usd: nextUnlock ? '0' : '5',
      operating_available_usd: '5',
      frozen_usd: '0',
      withdrawn_usd: '0',
    },
    page: { items: [], total: 0, page: 1, page_size: 20 },
  }
}

afterEach(() => {
  cleanup()
  for (const client of queryClients) client.clear()
  queryClients.clear()
  api.defaults.adapter = originalAdapter
  useAuthStore.setState({ auth: originalAuth })
  useGroupDisplayStore.getState().setGroups(originalGroups)
  localeState.language = 'en'
  vi.useRealTimers()
  vi.clearAllMocks()
})

function renderEarningsPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  })
  queryClients.add(client)
  render(
    <QueryClientProvider client={client}>
      <EarningsPanel />
    </QueryClientProvider>
  )
}

function renderRequestEarnings(language: string) {
  localeState.language = language
  const lines: OwnerEarningLine[] = [
    {
      id: 1,
      created_at: 1_700_000_000,
      model_name: 'gpt-4o-mini',
      group: 'default',
      request_id: 'req-small',
      revenue_usd: '0.00120000',
      earning_usd: '0.00031000',
    },
    {
      id: 2,
      created_at: 1_700_000_001,
      model_name: 'gpt-4o',
      group: 'default',
      request_id: 'req-standard',
      revenue_usd: '1250.25000000',
      earning_usd: '12.50000000',
    },
  ]
  installEarningsTransport({
    lines: () => ({ data: lines, total: 2, groups: ['default'] }),
  })
  renderEarningsPanel()
}

const laterPageLine: OwnerEarningLine = {
  id: 51,
  user_id: 8051,
  username: 'customer-after-first-page',
  created_at: 1_700_000_051,
  model_name: 'claude-target',
  group: 'later-page',
  request_id: 'req-page-51',
  revenue_usd: '1.25',
  earning_usd: '0.25',
}

function initialEarningLines(): OwnerEarningLine[] {
  return Array.from({ length: 50 }, (_, index) => ({
    id: index + 1,
    user_id: 1000 + index,
    username: `initial-customer-${index + 1}`,
    created_at: 1_700_000_000 + index,
    model_name: 'gpt-4o-mini',
    group: 'default',
    request_id: `req-initial-${index + 1}`,
    revenue_usd: '1.00',
    earning_usd: '0.10',
  }))
}

function installPagedEarningsTransport(search = '') {
  const firstPage = initialEarningLines()
  return installEarningsTransport({
    lines: (request) => {
      const groups = ['default', 'later-page']
      if (request.searchParams.get('search') === 'missing-record') {
        return { data: [], total: 0, groups }
      }
      if (
        (search && request.searchParams.get('search') === search) ||
        request.searchParams.get('group') === 'later-page'
      ) {
        return { data: [laterPageLine], total: 1, groups }
      }
      if (request.searchParams.get('p') === '2') {
        return { data: [laterPageLine], total: 51, groups }
      }
      return { data: firstPage, total: 51, groups }
    },
  })
}

async function expectFirstEarningRow() {
  // Locate the exact request first so jsdom only computes one row's accessible
  // name instead of walking all 50 rows on every retry.
  const table = screen.getByRole('table', { name: 'Request earnings' })
  const request = await within(table).findByText('req-initial-1')
  const row = request.closest('tr')
  expect(row).toHaveRole('row')
  expect(row).toBeVisible()
  expect(row).toHaveAccessibleName(/req-initial-1\b/)
}

it.each([
  ['model', 'claude-target'],
  ['request ID', 'req-page-51'],
  ['customer ID', '8051'],
  ['customer username', 'customer-after-first-page'],
])(
  'finds an earning beyond the first 50 rows when searching by %s',
  async (_field, search) => {
    const transport = installPagedEarningsTransport(search)
    renderEarningsPanel()
    await expectFirstEarningRow()

    fireEvent.change(
      screen.getByRole('textbox', { name: 'Filter by model or request ID' }),
      { target: { value: search } }
    )

    expect(
      await screen.findByRole('row', { name: /req-page-51/ })
    ).toBeInTheDocument()
    expect(screen.queryByRole('row', { name: /req-initial-1\b/ })).toBeNull()
    const request = transport.lineRequests.at(-1)
    expect(request?.searchParams.get('search')).toBe(search)
    expect(request?.searchParams.get('p')).toBe('1')
    expect(request?.searchParams.get('page_size')).toBe('50')
    expect(request?.searchParams.get('group')).toBeNull()
  }
)

it('offers groups from later pages and resets to page one when a group is selected', async () => {
  const transport = installPagedEarningsTransport()
  renderEarningsPanel()
  await expectFirstEarningRow()
  expect(
    screen.getByRole('option', { name: 'Later page group' })
  ).toBeInTheDocument()

  fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
  await screen.findByRole('row', { name: /req-page-51/ })
  expect(transport.lineRequests.at(-1)?.searchParams.get('p')).toBe('2')
  fireEvent.change(screen.getByRole('combobox', { name: 'Filter by group' }), {
    target: { value: 'later-page' },
  })

  await waitFor(() => {
    const request = transport.lineRequests.at(-1)
    expect(request?.searchParams.get('group')).toBe('later-page')
    expect(request?.searchParams.get('p')).toBe('1')
    expect(request?.searchParams.get('page_size')).toBe('50')
  })
  expect(
    await screen.findByRole('row', { name: /req-page-51/ })
  ).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Next page' })).toBeNull()
})

it('resets to page one when a search is entered after visiting page two', async () => {
  const transport = installPagedEarningsTransport('claude-target')
  renderEarningsPanel()
  await expectFirstEarningRow()
  fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
  await screen.findByRole('row', { name: /req-page-51/ })

  fireEvent.change(
    screen.getByRole('textbox', { name: 'Filter by model or request ID' }),
    { target: { value: 'claude-target' } }
  )

  await waitFor(() => {
    const request = transport.lineRequests.at(-1)
    expect(request?.searchParams.get('search')).toBe('claude-target')
    expect(request?.searchParams.get('p')).toBe('1')
  })
  expect(
    await screen.findByRole('row', { name: /req-page-51/ })
  ).toBeInTheDocument()
})

it('shows a search empty state and restores earnings when both filters are cleared', async () => {
  const transport = installPagedEarningsTransport()
  renderEarningsPanel()
  await expectFirstEarningRow()
  fireEvent.change(screen.getByRole('combobox', { name: 'Filter by group' }), {
    target: { value: 'default' },
  })
  await expectFirstEarningRow()
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Filter by model or request ID' }),
    { target: { value: 'missing-record' } }
  )

  expect(await screen.findByText('No results found')).toBeInTheDocument()
  expect(screen.queryByText('No earnings yet')).toBeNull()
  expect(screen.queryByText('req-initial-1')).toBeNull()
  const emptyRequest = transport.lineRequests.at(-1)
  expect(emptyRequest?.searchParams.get('search')).toBe('missing-record')
  expect(emptyRequest?.searchParams.get('group')).toBe('default')
  fireEvent.click(screen.getByRole('button', { name: 'Clear' }))

  await expectFirstEarningRow()
  expect(
    screen.getByRole('textbox', { name: 'Filter by model or request ID' })
  ).toHaveValue('')
  expect(screen.getByRole('combobox', { name: 'Filter by group' })).toHaveValue(
    ''
  )
  await waitFor(() => {
    const request = transport.lineRequests.at(-1)
    expect(request?.searchParams.get('p')).toBe('1')
    expect(request?.searchParams.get('search')).toBeNull()
    expect(request?.searchParams.get('group')).toBeNull()
  })
})

it('stops pagination when the server total is exactly one full page', async () => {
  installEarningsTransport({
    lines: () => ({
      data: initialEarningLines(),
      total: 50,
      groups: ['default'],
    }),
  })
  renderEarningsPanel()

  await expectFirstEarningRow()

  expect(screen.queryByRole('button', { name: 'Next page' })).toBeNull()
})

async function requestAmounts(requestId: string) {
  const row = await screen.findByRole('row', { name: new RegExp(requestId) })
  return within(row)
    .getAllByRole('cell')
    .slice(-2)
    .map((cell) => cell.textContent)
}

it.each(['en', 'zhCN'])(
  'displays small and regular USD amounts in the request earnings table for %s',
  async (language) => {
    renderRequestEarnings(language)

    expect(await requestAmounts('req-small')).toEqual(['$0.0012', '$0.00031'])
    expect(await requestAmounts('req-standard')).toEqual([
      '$1,250.25',
      '$12.50',
    ])
  }
)

it('keeps small revenue and earnings distinct when the locale falls back', async () => {
  renderRequestEarnings('invalid_locale!')

  const [revenue, earnings] = await requestAmounts('req-small')
  expect(revenue).toMatch(/^\$/)
  expect(earnings).toMatch(/^\$/)
  expect(revenue).not.toBe(earnings)
})

it('shows operating funds separately from mature withdrawable earnings', () => {
  render(
    <EarningsBalanceSummary
      balances={{
        ...earnings(1_700_000_005).balances,
        available_usd: '7',
        operating_available_usd: '12',
      }}
    />
  )
  const summary = screen.getByRole('region', { name: 'Earnings' })
  expect(within(summary).getByText('Available for operations')).toBeTruthy()
  expect(within(summary).getByText('$12.00')).toBeTruthy()
  expect(within(summary).getByText('$7.00')).toBeTruthy()
  expect(
    screen.getByText(
      /Operating funds can include spread earnings still within the 24-hour withdrawal hold\./
    )
  ).toBeTruthy()
})

it.each([
  {
    when: 'the unlock is five seconds away',
    unlock: 1_700_000_005,
    delay: 5_000,
  },
  { when: 'the unlock is overdue', unlock: 1_699_999_998, delay: 30_000 },
  {
    when: 'the device clock is years behind',
    unlock: 1_800_000_000,
    delay: 30_000,
  },
])(
  'refreshes cached earnings after $delay ms when $when and stops after release',
  async ({ unlock, delay }) => {
    vi.useFakeTimers({ now: 1_700_000_000_000 })
    const transport = installEarningsTransport({
      summary: (requestNumber) => earnings(requestNumber === 1 ? unlock : 0),
    })
    const client = new QueryClient({
      defaultOptions: { queries: { gcTime: Infinity, staleTime: 10_000 } },
    })
    queryClients.add(client)
    const mount = () =>
      renderHook(() => useOwnerEarnings(), {
        wrapper: ({ children }) => (
          <QueryClientProvider client={client}>{children}</QueryClientProvider>
        ),
      })

    const firstVisit = mount()
    await act(() => vi.advanceTimersByTimeAsync(0))
    firstVisit.unmount()
    mount()
    await act(() => vi.advanceTimersByTimeAsync(delay - 1))
    expect(transport.summaryRequests).toHaveLength(1)
    await act(() => vi.advanceTimersByTimeAsync(1))
    expect(transport.summaryRequests).toHaveLength(2)
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(transport.summaryRequests).toHaveLength(2)
  }
)
