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
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import {
  getModelProbeStatus,
  type ModelProbeGroupResult,
} from '@/features/model-status/api'
import {
  currentMonitorHour,
  simulatedUptime,
} from '@/features/model-status/lib/channel-monitoring'
import { formatSuccessRate } from '@/features/model-status/lib/channel-status'
import { useGroupDisplayStore } from '@/stores/adty-group-display-store'
import { useAuthStore } from '@/stores/auth-store'

import { UptimePanel } from '../components/overview/uptime-panel'

vi.mock('@/features/model-status/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/model-status/api')>()),
  getModelProbeStatus: vi.fn(),
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

let queryClient: QueryClient

function renderUptime(groups: ModelProbeGroupResult[]) {
  vi.mocked(getModelProbeStatus).mockResolvedValue({
    success: true,
    data: groups,
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <UptimePanel />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  useAuthStore.getState().auth.setUser({ id: 51, username: 'reader', role: 1 })
  useGroupDisplayStore.getState().setGroups([])
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  queryClient.clear()
  useAuthStore.getState().auth.reset()
  useGroupDisplayStore.getState().setGroups([])
  vi.mocked(getModelProbeStatus).mockReset()
})

it('shows one row per group with its provider status, multiplier and hourly success rate', async () => {
  const fixedNow = new Date('2026-12-15T10:00:00Z').getTime()
  vi.useFakeTimers({ now: fixedNow })
  const expectedRate = formatSuccessRate(
    simulatedUptime('hybrid', currentMonitorHour(fixedNow))
  )
  renderUptime([
    {
      categoryName: 'Hybrid',
      groupId: 'hybrid',
      groupRatio: 1.25,
      probeModel: 'test-model',
      monitorMode: 'hybrid',
      health: 'operational',
      statusReason: 'traffic',
      officialStatus: 'partial_outage',
      officialUptime: 0.98,
      trafficDataStatus: 'available',
      trafficScope: 'group',
      uptime: 0.5123,
      avgPingMs: 1450,
      monitors: [{ name: 'unrelated', status: 1, uptime: 1 }],
    },
  ])
  await act(() => vi.advanceTimersByTimeAsync(100))
  expect(screen.getByText('Hybrid')).toBeTruthy()
  expect(screen.getByText('Success rate').title).toBe('')
  for (const text of ['1.25×', 'test-model', 'Partial outage', expectedRate]) {
    expect(screen.getByText(text)).toBeTruthy()
  }
  expect(
    screen.queryByText(
      /unrelated|Running normally|51.23%|1.45s|heartbeat|latency/i
    )
  ).toBeNull()
  expect(screen.queryByRole('button', { name: /Create API Key/ })).toBeNull()
})

it('does not turn active, legacy, or invalid official readings into healthy routes', async () => {
  renderUptime([
    {
      categoryName: 'Paid',
      monitorMode: 'active',
      health: 'operational',
      uptime: 1,
    },
    {
      categoryName: 'Legacy',
      monitors: [{ name: 'old', status: 1, uptime: 1 }],
    },
    {
      categoryName: 'Disabled',
      monitorMode: 'hybrid',
      officialDataStatus: 'disabled',
      officialStatus: 'operational',
      trafficDataStatus: 'insufficient_samples',
      uptime: 1,
    },
  ])
  await screen.findByText('Legacy')
  expect(screen.getAllByText('No data')).toHaveLength(3)
  expect(screen.queryByText(/100\.00%|Running normally/)).toBeNull()
})

it('removes the overview reading and offers a retry when a refresh fails', async () => {
  renderUptime([
    {
      categoryName: 'Vendor',
      monitorMode: 'official',
      officialStatus: 'operational',
    },
  ])
  await screen.findByText('Running normally')
  vi.mocked(getModelProbeStatus).mockRejectedValueOnce(new Error('Offline'))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Offline')
  expect(screen.queryByText('Running normally')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Running normally')).toBeTruthy()
})

it('discards expired hybrid readings on arrival while showing the hourly success rate', async () => {
  const fixedNow = new Date('2026-12-15T10:00:00Z').getTime()
  vi.useFakeTimers({ now: fixedNow })
  const expectedRate = formatSuccessRate(
    simulatedUptime('Expired hybrid', currentMonitorHour(fixedNow))
  )
  renderUptime([
    {
      categoryName: 'Expired hybrid',
      monitorMode: 'hybrid',
      statusReason: 'official',
      health: 'operational',
      officialStatus: 'operational',
      officialUptime: 1,
      trafficDataStatus: 'available',
      trafficStatus: 'unknown',
      validUntil: 1,
      uptime: 0.96,
    },
  ])
  await act(() => vi.advanceTimersByTimeAsync(100))
  expect(screen.getByText('Expired hybrid')).toBeTruthy()
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(
    screen.queryByText(
      /Running normally|96\.00%|100\.00%|Based on official status/
    )
  ).toBeNull()
  expect(screen.getByText(expectedRate)).toBeTruthy()
})

it('keeps a current provider incident and rotates the hourly success rate at the hour boundary', async () => {
  const start = 1_799_999_998_000
  vi.useFakeTimers({ now: start })
  const rateBefore = formatSuccessRate(
    simulatedUptime('Hybrid', currentMonitorHour(start))
  )
  const rateAfter = formatSuccessRate(
    simulatedUptime('Hybrid', currentMonitorHour(start) + 1)
  )
  renderUptime([
    {
      categoryName: 'Hybrid',
      monitorMode: 'hybrid',
      statusReason: 'traffic',
      health: 'operational',
      trafficDataStatus: 'available',
      officialStatus: 'major_outage',
      uptime: 1,
      trafficValidUntil: 1_799_999_999,
      validUntil: 1_800_000_010,
      officialValidUntil: 1_800_000_008,
    },
  ])
  await act(() => vi.advanceTimersByTimeAsync(1_500))
  expect(screen.getByText(rateBefore)).toBeTruthy()
  expect(screen.getByText('Service outage')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(500))
  expect(screen.queryByText(rateBefore)).toBeNull()
  expect(screen.getByText(rateAfter)).toBeTruthy()
  expect(screen.getByText('Service outage')).toBeTruthy()
})
