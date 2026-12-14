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
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { PropsWithChildren } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { Dashboard } from '..'
import type { DashboardFilters } from '../types'

vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  getRouteApi: () => ({ useParams: () => ({ section: 'models' }) }),
  useNavigate: () => vi.fn(),
}))
vi.mock('@/components/layout', () => {
  const Slot = ({ children }: PropsWithChildren) => children
  return {
    SectionPageLayout: Object.assign(Slot, {
      Title: Slot,
      Description: Slot,
      Content: Slot,
      Actions: Slot,
    }),
  }
})
vi.mock('@/components/page-transition', () => ({
  FadeIn: ({ children }: PropsWithChildren) => children,
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { log_max_range_days: 365 }, loading: false }),
}))
vi.mock('@/lib/chart-theme', async (original) => ({
  ...(await original<typeof import('@/lib/chart-theme')>()),
  useChartPalette: () => ['#123456'],
}))
vi.mock('@/lib/theme-color', async (original) => ({
  ...(await original<typeof import('@/lib/theme-color')>()),
  useThemeColor: () => '#123456',
}))
vi.mock('@/lib/theme-radius', () => ({ useThemeRadiusPx: () => 4 }))
vi.mock('react-i18next', () => {
  const t = (key: string) => key
  return { useTranslation: () => ({ t, i18n: { language: 'en' } }) }
})
vi.mock('../components/overview/overview-dashboard', () => ({
  OverviewDashboard: () => null,
}))
vi.mock('../components/models/model-charts', () => ({
  ModelCharts: () => null,
}))
vi.mock('../components/models/consumption-distribution-chart', () => ({
  ConsumptionDistributionChart: () => null,
}))
vi.mock('../components/models/log-stat-cards', () => ({
  LogStatCards: ({ filters }: { filters: DashboardFilters }) => (
    <output aria-label='Applied range'>
      {filters.start_timestamp?.toISOString()} –{' '}
      {filters.end_timestamp?.toISOString()}
    </output>
  ),
}))
vi.mock('@/components/datetime-picker', () => ({
  DateTimePicker: ({
    placeholder,
    value,
    onChange,
  }: {
    placeholder: string
    value: Date
    onChange: (value: Date) => void
  }) => (
    <input
      aria-label={placeholder}
      value={value.toISOString()}
      onChange={(event) => onChange(new Date(event.target.value))}
    />
  ),
}))

beforeEach(() => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'administrator',
    role: ROLE.SUPER_ADMIN,
  })
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-01T02:59:59+08:00'))
})
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

async function mountModels() {
  render(<Dashboard />)
  await act(async () => {
    await vi.dynamicImportSettled()
  })
  return screen.getByLabelText('Applied range')
}

it('advances the default model range at the next Shanghai hour', async () => {
  const applied = await mountModels()
  const previous = applied.textContent
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000)
  })
  expect(applied.textContent).not.toBe(previous)
})

it('preserves both explicitly applied model dates across the next Shanghai hour', async () => {
  const applied = await mountModels()
  const start = '2026-11-05T01:00:00.000Z'
  const end = '2026-11-07T03:00:00.000Z'
  fireEvent.click(screen.getByRole('button', { name: 'Filter' }))
  fireEvent.change(screen.getByLabelText('Select start time'), {
    target: { value: start },
  })
  fireEvent.change(screen.getByLabelText('Select end time'), {
    target: { value: end },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Apply Filters' }))
  expect(applied.textContent).toBe(`${start} – ${end}`)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000)
  })
  expect(applied.textContent).toBe(`${start} – ${end}`)
})
