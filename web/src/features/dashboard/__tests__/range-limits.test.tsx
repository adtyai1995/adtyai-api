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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { getUserQuotaDates } from '../api'
import { ModelsChartPreferences } from '../components/models/models-chart-preferences'
import { ModelsFilter } from '../components/models/models-filter-dialog'
import { SummaryCards } from '../components/overview/summary-cards'
import { DEFAULT_DASHBOARD_CHART_PREFERENCES } from '../constants'
import {
  buildDefaultDashboardFilters,
  limitDashboardFilters,
} from '../lib/filters'
import type { DashboardFilters } from '../types'

const { statusState } = vi.hoisted(() => ({
  statusState: { status: { log_max_range_days: 1 }, loading: false },
}))

vi.mock('@/hooks/use-status', () => ({ useStatus: () => statusState }))
vi.mock('../api', () => ({ getUserQuotaDates: vi.fn() }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
        String(params?.[name] ?? '')
      ),
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

const preferences = {
  ...DEFAULT_DASHBOARD_CHART_PREFERENCES,
  defaultTimeRangeDays: 29,
}
const DAY_SECONDS = 86_400

function renderSummary() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const rootRoute = createRootRoute({ component: SummaryCards })
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }))
  statusState.status.log_max_range_days = 1
  statusState.loading = false
  useAuthStore.getState().auth.setUser({ id: 51, username: 'reader', role: 1 })
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
  vi.restoreAllMocks()
  vi.mocked(getUserQuotaDates).mockReset()
})

describe('dashboard range limits', () => {
  it('restores a saved 29-day default within the current one-day limit', () => {
    const filters = buildDefaultDashboardFilters(preferences, 1)
    expect(
      Number(filters.end_timestamp?.getTime()) -
        Number(filters.start_timestamp?.getTime())
    ).toBe(86_400_000)
  })

  it('disables oversized quick ranges and rejects a manually applied oversized range', async () => {
    const user = userEvent.setup()
    const onFilterChange = vi.fn()
    const currentFilters: DashboardFilters = {
      start_timestamp: new Date('2026-12-01T00:00:00Z'),
      end_timestamp: new Date('2026-12-03T00:00:00Z'),
      time_granularity: 'day',
    }
    render(
      <ModelsFilter
        preferences={preferences}
        currentFilters={currentFilters}
        maxRangeDays={1}
        onFilterChange={onFilterChange}
        onReset={vi.fn()}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Filter' }))

    for (const name of ['7 Days', '14 Days', '29 Days']) {
      expect(
        screen.getByRole('button', { name }).hasAttribute('disabled')
      ).toBe(true)
    }
    expect(screen.getByRole('alert').textContent).toContain(
      'The time range cannot exceed 1 days'
    )
    await user.click(screen.getByRole('button', { name: 'Apply Filters' }))
    expect(onFilterChange).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: '1 Day' }))
    await user.click(screen.getByRole('button', { name: 'Apply Filters' }))
    const applied = onFilterChange.mock.calls[0]?.[0] as DashboardFilters
    expect(
      Number(applied.end_timestamp?.getTime()) -
        Number(applied.start_timestamp?.getTime())
    ).toBe(86_400_000)
  })

  it('replaces an oversized saved preference before saving it again', async () => {
    const user = userEvent.setup()
    const onPreferencesChange = vi.fn()
    render(
      <ModelsChartPreferences
        preferences={preferences}
        maxRangeDays={7}
        onPreferencesChange={onPreferencesChange}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Preferences' }))
    await user.click(screen.getByRole('button', { name: 'Save Preferences' }))
    expect(onPreferencesChange).toHaveBeenCalledWith({
      ...preferences,
      defaultTimeRangeDays: 7,
    })
  })

  it('keeps 29-day ranges available when the supplied administrator limit permits them', async () => {
    const user = userEvent.setup()
    render(
      <ModelsFilter
        preferences={preferences}
        currentFilters={buildDefaultDashboardFilters(preferences)}
        maxRangeDays={366}
        onFilterChange={vi.fn()}
        onReset={vi.fn()}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Filter' }))
    expect(
      screen.getByRole('button', { name: '29 Days' }).hasAttribute('disabled')
    ).toBe(false)
  })

  it('loads the complete month and seven-day summary in bounded sequential requests without counting boundaries twice', async () => {
    const now = new Date('2026-12-16T12:00:00Z')
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(now)
    const nowSeconds = Math.floor(now.getTime() / 1000)
    const monthStartSeconds = Date.parse('2026-12-01T00:00:00+08:00') / 1000
    const boundary = monthStartSeconds + DAY_SECONDS
    const rows = [
      { created_at: monthStartSeconds, quota: 500_000 },
      { created_at: boundary, quota: 1_000_000 },
      { created_at: nowSeconds, quota: 3_500_000, count: 13, token_used: 123 },
    ]
    const requests: Array<{ start_timestamp: number; end_timestamp: number }> =
      []
    let active = 0
    let maxActive = 0
    vi.mocked(getUserQuotaDates).mockImplementation(async (params) => {
      requests.push(params)
      active++
      maxActive = Math.max(maxActive, active)
      await Promise.resolve()
      active--
      if (
        Math.min(params.end_timestamp, nowSeconds) - params.start_timestamp >
        DAY_SECONDS
      ) {
        return {
          success: false,
          message: 'The time range cannot exceed 1 days',
        }
      }
      return {
        success: true,
        data: rows.filter(
          (row) =>
            row.created_at >= params.start_timestamp &&
            row.created_at <= params.end_timestamp
        ),
      }
    })
    renderSummary()

    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    )
    expect(await screen.findByText('$10')).toBeTruthy()
    expect(screen.getByText('$1')).toBeTruthy()
    expect(screen.getByText('13')).toBeTruthy()
    expect(screen.getByText('123')).toBeTruthy()
    expect(maxActive).toBe(1)
    expect(requests.length).toBeGreaterThan(1)
    expect(requests[0]?.start_timestamp).toBe(monthStartSeconds)
    expect(requests.at(-1)?.end_timestamp).toBe(nowSeconds + 3600)
    for (let index = 1; index < requests.length; index++) {
      expect(requests[index]?.start_timestamp).toBe(
        Number(requests[index - 1]?.end_timestamp) + 1
      )
    }
  })

  it('refreshes a mounted summary at Shanghai midnight and starts the new month', async () => {
    statusState.status.log_max_range_days = 365
    vi.useFakeTimers()
    const midnight = Date.parse('2026-12-01T00:00:00+08:00')
    vi.setSystemTime(midnight - 1000)
    const november = { created_at: midnight / 1000 - 3600, quota: 1_500_000 }
    const december = { created_at: midnight / 1000, quota: 4_000_000 }
    vi.mocked(getUserQuotaDates).mockImplementation(async () => ({
      success: true,
      data: Date.now() < midnight ? [november] : [november, december],
    }))

    renderSummary()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100)
    })
    expect(screen.getByText('$3')).toBeTruthy()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    const calls = vi.mocked(getUserQuotaDates).mock.calls
    expect(calls).toHaveLength(2)
    expect(calls.at(-1)?.[0].end_timestamp).toBeGreaterThan(
      calls[0][0].end_timestamp
    )
    // The hour change starts a new query when React commits the render above.
    // Run the query observer's scheduled notification before reading its result.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(screen.getByText('$8')).toBeTruthy()
  })

  it.each(['UTC', 'America/New_York', 'Asia/Shanghai'])(
    'uses Shanghai day and month boundaries when the browser zone is %s',
    async (timezone) => {
      vi.stubEnv('TZ', timezone)
      vi.useFakeTimers({ toFake: ['Date'] })
      vi.setSystemTime(new Date('2026-12-01T01:00:00+08:00'))
      const rows = [
        {
          created_at: Date.parse('2026-11-30T23:00:00+08:00') / 1000,
          quota: 500_000,
          count: 1,
          token_used: 10,
        },
        {
          created_at: Date.parse('2026-12-01T00:00:00+08:00') / 1000,
          quota: 1_000_000,
          count: 2,
          token_used: 20,
        },
      ]
      vi.mocked(getUserQuotaDates).mockImplementation(async (params) => ({
        success: true,
        data: rows.filter(
          (row) =>
            row.created_at >= params.start_timestamp &&
            row.created_at <= params.end_timestamp
        ),
      }))

      renderSummary()

      expect(await screen.findByText('$2')).toBeTruthy()
      expect(screen.getByText('2')).toBeTruthy()
      expect(screen.getByText('20')).toBeTruthy()
    }
  )

  it.each([
    {
      scenario: 'an allowed historical interval',
      filters: {
        start_timestamp: new Date('2026-11-03T12:00:00Z'),
        end_timestamp: new Date('2026-11-04T12:00:00Z'),
      },
      maxDays: 1,
    },
    {
      scenario: 'a current interval with a future bucket buffer',
      filters: {
        start_timestamp: new Date('2026-12-04T12:00:00Z'),
        end_timestamp: new Date('2026-12-05T13:00:00Z'),
      },
      maxDays: 1,
    },
    {
      scenario: 'a missing start with an allowed hourly default',
      filters: { time_granularity: 'hour' as const },
      maxDays: 365,
    },
  ])('preserves $scenario', ({ filters, maxDays }) => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-12-05T12:00:00Z'))
    expect(limitDashboardFilters(filters, maxDays)).toBe(filters)
  })
})
