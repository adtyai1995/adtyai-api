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

import { UptimePanel } from '@/features/dashboard/components/overview/uptime-panel'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ModelStatusPage } from '..'
import {
  MODEL_PROBE_STATUS_QUERY_KEY,
  type ModelProbeGroupResult,
} from '../api'

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn() }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

const live: ModelProbeGroupResult = {
  categoryName: 'Primary',
  monitorMode: 'traffic',
  health: 'operational',
  statusReason: 'traffic',
  trafficStatus: 'operational',
  trafficDataStatus: 'available',
  uptime: 1,
}

function response(...groups: ModelProbeGroupResult[]) {
  return { data: { success: true, data: groups } }
}

let client: QueryClient
function renderStatus(...groups: ModelProbeGroupResult[]) {
  const request = vi.spyOn(api, 'get').mockResolvedValue(response(...groups))
  render(
    <QueryClientProvider client={client}>
      <ModelStatusPage />
    </QueryClientProvider>
  )
  return request
}

beforeEach(() => {
  client = new QueryClient()
  useAuthStore.getState().auth.setUser({ id: 51, username: 'reader', role: 1 })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

it('retires cached cards and the green summary on a failed refresh until retry succeeds', async () => {
  const request = renderStatus(live)
  await screen.findByText('All operational')
  request.mockResolvedValueOnce({
    data: { success: false, message: 'Monitor offline' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByText('Monitor offline')
  expect(screen.queryByText(/All operational|^Healthy$|100.00%/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('All operational')).toBeTruthy()
})

it('expires each group at its own server deadline even with auto-refresh off', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus(
    { ...live, validUntil: 1_800_000_002 },
    { ...live, categoryName: 'Other', validUntil: 1_800_000_005 }
  )
  await act(() => vi.advanceTimersByTimeAsync(1_999))
  expect(screen.getByText('All operational')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.queryByText('All operational')).toBeNull()
  expect(screen.getByText('Healthy')).toBeTruthy()
  expect(screen.getByText('Stale data')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(3_000))
  expect(screen.queryByText('Healthy')).toBeNull()
  expect(screen.getAllByText('Stale data')).toHaveLength(2)
})

it('cancels a superseded GET and ignores its late success after a newer outage', async () => {
  const request = renderStatus(live)
  await screen.findByText('All operational')
  let finish!: (value: ReturnType<typeof response>) => void
  const pending = new Promise<ReturnType<typeof response>>((resolve) => {
    finish = resolve
  })
  request.mockReturnValueOnce(pending).mockResolvedValueOnce(
    response({
      ...live,
      health: 'major_outage',
      trafficStatus: 'major_outage',
      uptime: 0,
    })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  const signal = request.mock.calls.at(-1)?.[1]?.signal
  await act(() =>
    client.invalidateQueries({ queryKey: MODEL_PROBE_STATUS_QUERY_KEY })
  )
  await screen.findByText('Major outage')
  await act(async () => {
    finish(response(live))
    await pending
  })
  expect(signal?.aborted).toBe(true)
  expect(screen.getByText('Service disruption')).toBeTruthy()
  expect(screen.queryByText('Healthy')).toBeNull()
})

it('catches up immediately when a suspended tab returns after expiry', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({ ...live, validUntil: 1_800_000_010 })
  await act(() => vi.advanceTimersByTimeAsync(1_000))
  expect(screen.getByText('All operational')).toBeTruthy()
  vi.setSystemTime(1_800_000_020_000)
  fireEvent(document, new Event('visibilitychange'))
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(screen.queryByText('All operational')).toBeNull()
})

it('expires an older provider reading without replacing the current site result', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({
    ...live,
    monitorMode: 'hybrid',
    officialStatus: 'major_outage',
    officialValidUntil: 1_800_000_002,
    validUntil: 1_800_000_008,
  })
  await act(() => vi.advanceTimersByTimeAsync(1_999))
  expect(screen.getByText('Major outage')).toBeTruthy()
  expect(screen.getByText('Conflicting status reports')).toBeTruthy()
  expect(screen.queryByText('All operational')).toBeNull()
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.queryByText('Major outage')).toBeNull()
  expect(screen.getByText('All operational')).toBeTruthy()
  expect(screen.getByText('Healthy')).toBeTruthy()
  expect(screen.getByText('Stale data')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(6_000))
  expect(screen.queryByText('Healthy')).toBeNull()
})

it('retains a live provider incident when site traffic expires, until the provider deadline', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({
    ...live,
    monitorMode: 'hybrid',
    officialName: 'Vendor',
    officialStatus: 'major_outage',
    officialDataStatus: 'available',
    officialUptime: 0.81,
    officialValidUntil: 1_800_000_008,
    validUntil: 1_800_000_002,
    uptime: 0.98,
  })
  await act(() => vi.advanceTimersByTimeAsync(2_000))
  expect(screen.getByText('Official fallback')).toBeTruthy()
  expect(screen.getByText('Major outage')).toBeTruthy()
  expect(screen.getByText('Service disruption')).toBeTruthy()
  expect(screen.getByText('81.00%')).toBeTruthy()
  expect(screen.getByText('98.00%')).toBeTruthy()
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(screen.queryByText('Healthy')).toBeNull()
  await act(() => vi.advanceTimersByTimeAsync(6_000))
  expect(screen.queryByText(/Major outage|81.00%|Official fallback/)).toBeNull()
  expect(screen.getByText('98.00%')).toBeTruthy()
})

it('expires an official fallback at its own deadline even when the group deadline is later', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({
    categoryName: 'Quiet',
    monitorMode: 'hybrid',
    statusReason: 'official',
    health: 'operational',
    officialStatus: 'operational',
    officialValidUntil: 1_800_000_002,
    validUntil: 1_800_000_008,
  })
  await act(() => vi.advanceTimersByTimeAsync(2_000))
  expect(screen.queryByText(/^Healthy$|Official fallback/)).toBeNull()
  expect(screen.getByText('Stale data')).toBeTruthy()
})

it('shows a partial outage when a major outage is the only known reading', async () => {
  renderStatus(
    {
      ...live,
      health: 'major_outage',
      trafficStatus: 'major_outage',
      uptime: 0,
    },
    { categoryName: 'Quiet', monitorMode: 'traffic', health: 'unknown' }
  )
  expect(await screen.findByText('Partial outage')).toBeTruthy()
  expect(screen.queryByText('Insufficient probe data')).toBeNull()
})

it('retires local metrics and their healthy conclusion at the 24h deadline with polling off', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  const request = renderStatus({
    ...live,
    avgPingMs: 210,
    trafficValidUntil: 1_800_000_002,
    validUntil: 1_800_000_008,
    heartbeats: [
      { time: '2026-12-01T00:00:00Z', source: 'traffic', status: 1, ping: 210 },
    ],
  })
  await act(() => vi.advanceTimersByTimeAsync(1_999))
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  expect(screen.getByText('All operational')).toBeTruthy()
  expect(screen.getByText('100.00%')).toBeTruthy()
  expect(screen.getByText('210ms')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(
    screen.queryByText(/^Healthy$|All operational|100\.00%|210ms/)
  ).toBeNull()
  expect(screen.queryByLabelText(/210ms/)).toBeNull()
  expect(screen.getByText('24h traffic data expired')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(1)
})

it('keeps recent failures and official data on separate deadlines after local metrics expire', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({
    ...live,
    monitorMode: 'hybrid',
    health: 'major_outage',
    trafficStatus: 'major_outage',
    uptime: 0.79,
    avgPingMs: 330,
    officialStatus: 'operational',
    officialUptime: 0.99,
    trafficValidUntil: 1_800_000_002,
    validUntil: 1_800_000_004,
    officialValidUntil: 1_800_000_007,
  })
  await act(() => vi.advanceTimersByTimeAsync(2_000))
  expect(screen.queryByText(/79.00%|330ms/)).toBeNull()
  expect(screen.getByText('Major outage')).toBeTruthy()
  expect(screen.getByText('Service disruption')).toBeTruthy()
  expect(screen.getByText('99.00%')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(2_000))
  expect(screen.queryByText('Major outage')).toBeNull()
  expect(screen.queryByText('Stale data')).toBeNull()
  expect(screen.getByText('24h traffic data expired')).toBeTruthy()
  expect(screen.getByText('Official fallback')).toBeTruthy()
  expect(screen.getByText('99.00%')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(3_000))
  expect(screen.queryByText(/^Healthy$|99\.00%|Official fallback/)).toBeNull()
})

it('preserves a confirmed provider conflict when a different group expires', async () => {
  vi.useFakeTimers({ now: 1800000000000 })
  renderStatus(
    {
      ...live,
      monitorMode: 'hybrid',
      officialStatus: 'major_outage',
      officialValidUntil: 1800000600,
      validUntil: 1800000200,
    },
    { ...live, categoryName: 'Other', validUntil: 1800000002 }
  )
  await act(() => vi.advanceTimersByTimeAsync(2000))
  expect(screen.getByText('Major outage')).toBeTruthy()
  expect(screen.getByText('Conflicting status reports')).toBeTruthy()
})
it('uses server time and steps down overlapping official impacts independently of the site and paid history in both views', async () => {
  const serverTime = 1800000000
  vi.useFakeTimers({ now: (serverTime - 120) * 1000 })
  const get = vi.spyOn(api, 'get').mockResolvedValue(
    response(
      {
        ...live,
        serverTime,
        monitorMode: 'hybrid',
        validUntil: serverTime + 1,
        trafficValidUntil: serverTime + 2,
        officialDataStatus: 'available',
        officialStatus: 'major_outage',
        officialValidUntil: serverTime + 3,
        officialImpacts: {
          major_outage: serverTime + 3,
          maintenance: serverTime + 4,
          degraded: serverTime + 5,
        },
      },
      {
        categoryName: 'Paid',
        monitorMode: 'active',
        health: 'operational',
        statusReason: 'active',
        activeDataStatus: 'available',
        uptime: 0.5,
        avgPingMs: 75,
        serverTime,
        validUntil: serverTime + 10,
        activeMetricsValidUntil: serverTime + 2,
      }
    )
  )
  render(
    <QueryClientProvider client={client}>
      <ModelStatusPage />
      <UptimePanel />
    </QueryClientProvider>
  )
  await act(() => vi.advanceTimersByTimeAsync(500))
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  expect(screen.getAllByText('50.00%')).toHaveLength(2)
  await act(() => vi.advanceTimersByTimeAsync(1500))
  expect(screen.queryByText(/50.00%|100.00%|75 ?ms/)).toBeNull()
  expect(screen.getAllByText('Healthy')).toHaveLength(2)
  expect(screen.getAllByText('Major outage')).toHaveLength(2)
  for (const state of ['Maintenance', 'Degraded', 'Stale data']) {
    await act(() => vi.advanceTimersByTimeAsync(1000))
    expect(screen.getAllByText(state)).toHaveLength(2)
  }
  expect(get).toHaveBeenCalledTimes(1)
})
it('lets a slow automatic refresh finish across the next polling tick', async () => {
  vi.useFakeTimers({ now: 1800000000000 })
  const request = renderStatus(live)
  await act(() => vi.advanceTimersByTimeAsync(100))
  let finish!: (value: ReturnType<typeof response>) => void
  request.mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve
    })
  )
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '30' },
  })
  await act(() => vi.advanceTimersByTimeAsync(30000))
  await act(() => vi.advanceTimersByTimeAsync(30000))
  expect(request).toHaveBeenCalledTimes(2)
  await act(async () => {
    finish(
      response({
        ...live,
        health: 'major_outage',
        trafficStatus: 'major_outage',
      })
    )
  })
  await act(() => vi.advanceTimersByTimeAsync(5))
  expect(screen.getByText('Service disruption')).toBeTruthy()
})
