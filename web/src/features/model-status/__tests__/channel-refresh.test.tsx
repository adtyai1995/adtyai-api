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
  monitorMode: 'hybrid',
  officialDataStatus: 'available',
  officialStatus: 'operational',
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
  expect(
    screen.queryByText(/All operational|^Running normally$|\d+\.\d{2}%/)
  ).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('All operational')).toBeTruthy()
})

it('expires each group at its own server deadline even with auto-refresh off', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus(
    { ...live, officialValidUntil: 1_800_000_002 },
    { ...live, categoryName: 'Other', officialValidUntil: 1_800_000_005 }
  )
  await act(() => vi.advanceTimersByTimeAsync(1_999))
  expect(screen.getByText('All operational')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.getByText('All operational')).toBeTruthy()
  expect(screen.getByText('Running normally')).toBeTruthy()
  expect(screen.getByText('Stale data')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(3_000))
  expect(screen.queryByText('Running normally')).toBeNull()
  expect(screen.getAllByText('Stale data')).toHaveLength(2)
  expect(screen.queryByText('All operational')).toBeNull()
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
      officialStatus: 'major_outage',
      uptime: 0,
    })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  const signal = request.mock.calls.at(-1)?.[1]?.signal
  await act(() =>
    client.invalidateQueries({ queryKey: MODEL_PROBE_STATUS_QUERY_KEY })
  )
  await screen.findByText('Service outage')
  await act(async () => {
    finish(response(live))
    await pending
  })
  expect(signal?.aborted).toBe(true)
  expect(screen.getByText('All groups affected')).toBeTruthy()
  expect(screen.queryByText('Running normally')).toBeNull()
})

it('catches up immediately when a suspended tab returns after expiry', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({ ...live, officialValidUntil: 1_800_000_010 })
  await act(() => vi.advanceTimersByTimeAsync(1_000))
  expect(screen.getByText('All operational')).toBeTruthy()
  vi.setSystemTime(1_800_000_020_000)
  fireEvent(document, new Event('visibilitychange'))
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(screen.queryByText('All operational')).toBeNull()
})

it('expires a provider incident without substituting a recent healthy site reading', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({
    ...live,
    officialStatus: 'major_outage',
    officialValidUntil: 1_800_000_002,
    validUntil: 1_800_000_008,
    uptime: 0.12,
  })
  await act(() => vi.advanceTimersByTimeAsync(1_999))
  expect(screen.getByText('Service outage')).toBeTruthy()
  expect(screen.getByText('All groups affected')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(
    screen.queryByText(
      /Service outage|Running normally|All operational|All groups affected/
    )
  ).toBeNull()
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(screen.getByText('12.00%')).toBeTruthy()
})

it('retains the official status after local health expires without showing the vendor percentage', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderStatus({
    ...live,
    officialUptime: 0.81,
    officialValidUntil: 1_800_000_008,
    validUntil: 1_800_000_002,
    uptime: 0.12,
  })
  await act(() => vi.advanceTimersByTimeAsync(2_000))
  expect(screen.getByText('Running normally')).toBeTruthy()
  expect(screen.getByText('12.00%')).toBeTruthy()
  expect(screen.queryByText(/81.00%|Stale data/)).toBeNull()
  await act(() => vi.advanceTimersByTimeAsync(6_000))
  expect(screen.queryByText('Running normally')).toBeNull()
  expect(screen.getByText('12.00%')).toBeTruthy()
})

it('expires a provider reading at its own deadline even when the group deadline is later', async () => {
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
  expect(screen.queryByText(/^Running normally$|Official fallback/)).toBeNull()
  expect(screen.getByText('Stale data')).toBeTruthy()
})

it('counts only known groups when the only reading is an outage', async () => {
  renderStatus(
    {
      ...live,
      health: 'major_outage',
      officialStatus: 'major_outage',
      uptime: 0,
    },
    { categoryName: 'Quiet', monitorMode: 'traffic', health: 'unknown' }
  )
  expect(await screen.findByText('All groups affected')).toBeTruthy()
})

it('retires traffic health on both pages before the 24h measurements expire', async () => {
  const serverTime = 1_800_000_000
  vi.useFakeTimers({ now: serverTime * 1000 })
  vi.spyOn(api, 'get').mockResolvedValue(
    response({
      ...live,
      monitorMode: 'traffic',
      serverTime,
      validUntil: serverTime + 2,
      trafficValidUntil: serverTime + 90,
    })
  )
  render(
    <QueryClientProvider client={client}>
      <ModelStatusPage />
      <UptimePanel />
    </QueryClientProvider>
  )
  await act(() => vi.advanceTimersByTimeAsync(1000))
  expect(screen.getAllByText('Running normally')).toHaveLength(2)
  expect(screen.getByText('All operational')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(1000))
  expect(screen.getAllByText('Stale data')).toHaveLength(2)
  expect(screen.getAllByText('100.00%')).toHaveLength(2)
  expect(
    screen.queryByText(
      /All operational|groups affected|Incomplete provider data/
    )
  ).toBeNull()
})

it('marks a confirmed low-sample failure as stale when auto-refresh is off', async () => {
  const serverTime = 1_800_000_000
  vi.useFakeTimers({ now: serverTime * 1000 })
  const request = renderStatus({
    categoryName: 'Quiet',
    monitorMode: 'traffic',
    trafficDataStatus: 'insufficient_samples',
    trafficStatus: 'degraded',
    serverTime,
    validUntil: serverTime + 600,
  })
  await act(() => vi.advanceTimersByTimeAsync(1_000))
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  await act(() => vi.advanceTimersByTimeAsync(598_999))
  expect(screen.getByText('Degraded')).toBeTruthy()
  expect(screen.getByText('All groups affected')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(screen.queryByText(/All groups affected|All operational/)).toBeNull()
  expect(request).toHaveBeenCalledTimes(1)
})

it('refreshes both expired measurements together before the next polling tick', async () => {
  const serverTime = 1800000000
  vi.useFakeTimers({ now: (serverTime - 120) * 1000 })
  const request = renderStatus(
    { ...live, serverTime, trafficValidUntil: serverTime + 2, avgPingMs: 450 },
    {
      categoryName: 'Paid',
      monitorMode: 'active',
      serverTime,
      activeDataStatus: 'available',
      activeMetricsValidUntil: serverTime + 2,
      uptime: 0.3,
    }
  )
  await act(() => vi.advanceTimersByTimeAsync(1900))
  expect(screen.getByText('450ms')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(1)
  request.mockResolvedValueOnce(
    response(
      {
        ...live,
        serverTime: serverTime + 2,
        trafficValidUntil: serverTime + 70,
        uptime: 0.92,
        avgPingMs: 300,
      },
      {
        categoryName: 'Paid',
        monitorMode: 'active',
        activeDataStatus: 'available',
        uptime: 0.4,
      }
    )
  )
  await act(() => vi.advanceTimersByTimeAsync(100))
  await act(() => vi.advanceTimersByTimeAsync(10))
  expect(screen.getByText('92.00%')).toBeTruthy()
  expect(screen.getByText('300ms')).toBeTruthy()
  expect(screen.getByText('40.00%')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(2)
})

it('keeps the actual snapshot time when auto-refresh is off for an hour', async () => {
  vi.useFakeTimers({ now: Date.parse('2026-12-15T10:00:00Z') })
  const request = renderStatus({
    ...live,
    heartbeats: [{ time: '2026-12-15T10:00:00Z', status: 1, ping: 100 }],
  })
  await act(() => vi.advanceTimersByTimeAsync(100))
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  await act(() => vi.advanceTimersByTimeAsync(3600000))
  expect(screen.queryByText('Now')).toBeNull()
  expect(screen.getByText('12-15 18:00')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(1)
})

it('clears rolling metrics at the traffic deadline even with auto-refresh off', async () => {
  vi.useFakeTimers({ now: 1_799_999_998_000 })
  const request = renderStatus({
    ...live,
    avgPingMs: 450,
    trafficValidUntil: 1_799_999_999,
    officialValidUntil: 1_800_000_010,
  })
  await act(() => vi.advanceTimersByTimeAsync(500))
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '0' },
  })
  expect(screen.getByText('100.00%')).toBeTruthy()
  expect(screen.getByText('450ms')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(500))
  expect(screen.queryByText(/100\.00%|450ms/)).toBeNull()
  expect(screen.getByText('Running normally')).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(1)
})

it('uses server time and steps down overlapping official impacts independently of the site and paid history in both views', async () => {
  const serverTime = 1800000000
  const startMs = (serverTime - 120) * 1000
  vi.useFakeTimers({ now: startMs })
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
  expect(screen.getByText('75ms')).toBeTruthy()
  expect(screen.getAllByText('100.00%')).toHaveLength(2)
  get.mockResolvedValueOnce(
    response(
      {
        ...live,
        serverTime: serverTime + 2,
        officialStatus: 'major_outage',
        officialImpacts: {
          major_outage: serverTime + 3,
          maintenance: serverTime + 4,
          degraded: serverTime + 5,
        },
        trafficDataStatus: 'insufficient_samples',
        uptime: null,
      },
      {
        categoryName: 'Paid',
        monitorMode: 'active',
        activeDataStatus: 'no_data',
      }
    )
  )
  await act(() => vi.advanceTimersByTimeAsync(1500))
  expect(screen.queryByText(/50\.00%|100\.00%|75 ?ms/)).toBeNull()
  // The metrics expire first. React Query publishes the new snapshot on its next tick.
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.getAllByText('No data')).toHaveLength(2)
  expect(screen.getAllByText('Service outage')).toHaveLength(2)
  for (const state of ['Under maintenance', 'Degraded', 'Stale data']) {
    await act(() => vi.advanceTimersByTimeAsync(1000))
    expect(screen.getAllByText(state)).toHaveLength(2)
  }
  expect(get).toHaveBeenCalledTimes(2)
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
        officialStatus: 'major_outage',
      })
    )
  })
  await act(() => vi.advanceTimersByTimeAsync(5))
  expect(screen.getByText('All groups affected')).toBeTruthy()
})
