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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  getModelProbeStatus,
  type ModelProbeGroupResult,
} from '@/features/model-status/api'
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

describe('overview probe latency', () => {
  it('omits average latency when every probe failed, including zero-duration failures', async () => {
    renderUptime([
      {
        categoryName: 'Unavailable group',
        probeModel: 'unavailable-model',
        status: 0,
        statusLabel: 'down',
        uptime: 0,
        heartbeats: [
          { status: 0, time: '2026-12-01T00:00:00Z', ping: 0 },
          { status: 0, time: '2026-12-01T00:10:00Z', ping: 1500 },
        ],
      },
    ])

    expect(await screen.findByText('unavailable-model')).toBeTruthy()
    expect(screen.getByText('0.00%')).toBeTruthy()
    expect(screen.queryByText(/^\d+(?:\.\d+)?(?: ms|s)$/)).toBeNull()
  })

  it('averages successful heartbeat durations while excluding failed probes', async () => {
    renderUptime([
      {
        categoryName: 'Mixed group',
        probeModel: 'mixed-model',
        status: 1,
        statusLabel: 'up',
        uptime: 2 / 3,
        heartbeats: [
          { status: 1, time: '2026-12-01T00:00:00Z', ping: 100 },
          { status: 0, time: '2026-12-01T00:10:00Z', ping: 2000 },
          { status: 1, time: '2026-12-01T00:20:00Z', ping: 300 },
        ],
      },
    ])

    expect(await screen.findByText('200 ms')).toBeTruthy()
    expect(screen.getByText('66.67%')).toBeTruthy()
  })

  it('does not replace a failed secondary model latency with the primary model average', async () => {
    renderUptime([
      {
        categoryName: 'Multi-model group',
        probeModel: 'primary-model',
        avgPingMs: 800,
        models: [
          {
            model: 'secondary-model',
            status: 0,
            statusLabel: 'down',
            uptime: 0,
            heartbeats: [
              { status: 0, time: '2026-12-01T00:10:00Z', ping: 1500 },
            ],
          },
        ],
      },
    ])

    expect(await screen.findByText('secondary-model')).toBeTruthy()
    expect(screen.getByText('0.00%')).toBeTruthy()
    expect(screen.queryByText(/^\d+(?:\.\d+)?(?: ms|s)$/)).toBeNull()
  })

  it('expands every model in a complete legacy group response', async () => {
    renderUptime([
      {
        categoryName: 'Legacy multi-model group',
        status: 1,
        statusLabel: 'up',
        uptime: 0.99,
        avgPingMs: 400,
        lastCheckedAt: '2026-12-01T00:10:00Z',
        heartbeats: [
          { status: 1, time: '2026-12-01T00:10:00Z', ping: 400 },
        ],
        models: [
          {
            model: 'legacy-primary',
            status: 1,
            statusLabel: 'up',
            uptime: 1,
            heartbeats: [
              { status: 1, time: '2026-12-01T00:10:00Z', ping: 300 },
            ],
          },
          {
            model: 'legacy-secondary',
            status: 0,
            statusLabel: 'down',
            uptime: 0,
            heartbeats: [
              { status: 0, time: '2026-12-01T00:10:00Z', ping: 1500 },
            ],
          },
        ],
      },
    ])

    expect(await screen.findByText('legacy-primary')).toBeTruthy()
    expect(screen.getByText('legacy-secondary')).toBeTruthy()
    expect(screen.getByText('100.00%')).toBeTruthy()
    expect(screen.getByText('0.00%')).toBeTruthy()
  })

  it('uses a legacy monitor own successful samples instead of the group average', async () => {
    renderUptime([
      {
        categoryName: 'Legacy group',
        avgPingMs: 800,
        monitors: [
          {
            name: 'legacy-secondary-model',
            status: 1,
            uptime: 1,
            heartbeats: [
              { status: 1, time: '2026-12-01T00:10:00Z', ping: 300 },
            ],
          },
        ],
      },
    ])

    expect(await screen.findByText('300 ms')).toBeTruthy()
    expect(screen.getByText('100.00%')).toBeTruthy()
  })

  it('renders group health, both sources and hourly history instead of legacy rows', async () => {
    renderUptime([
      {
        categoryName: 'Hybrid',
        groupId: 'hybrid',
        platform: 'VendorX',
        monitorMode: 'hybrid',
        health: 'operational',
        statusReason: 'traffic',
        trafficStatus: 'operational',
        trafficScope: 'group',
        officialStatus: 'partial_outage',
        officialName: 'Status Page',
        officialPeriod: '30d',
        officialUptime: 0.98,
        uptime: 0.995,
        avgPingMs: 1450,
        latencyKind: 'task',
        monitors: [{ name: 'unrelated', status: 0, uptime: 0 }],
      },
    ])
    expect(await screen.findByText('Hybrid')).toBeTruthy()
    expect(screen.queryByText('unrelated')).toBeNull()
    expect(screen.getByText(/Based on site traffic/i)).toBeTruthy()
    expect(screen.getByText('Partial outage')).toBeTruthy()
    expect(screen.getByText('98.00%')).toBeTruthy()
    expect(screen.getByText('99.50%')).toBeTruthy()
    expect(screen.getByText('Average task time')).toBeTruthy()
    expect(screen.getByText('1.45s')).toBeTruthy()
    expect(screen.getAllByRole('img')).toHaveLength(24)
  })

  it('never displays a stale official reading or an unsampled group as zero or healthy', async () => {
    renderUptime([
      {
        categoryName: 'Expired',
        monitorMode: 'official',
        health: 'stale',
        officialStatus: 'stale',
        officialUptime: 0,
        status: 1,
        monitors: [{ name: 'expired-row', status: 1, uptime: 1 }],
      },
      {
        categoryName: 'Empty',
        monitorMode: 'active',
        health: 'unknown',
        status: -1,
        uptime: null,
        models: [
          {
            model: 'outdated',
            status: 1,
            statusLabel: 'up',
            uptime: 1,
            avgPingMs: 300,
            heartbeats: [],
          },
        ],
      },
    ])
    expect(await screen.findByText('Stale data')).toBeTruthy()
    expect(screen.getByText('No samples')).toBeTruthy()
    expect(screen.queryByText(/%|Healthy|outdated|expired-row/)).toBeNull()
  })

  it('shows 24h figures independently when current traffic is unknown', async () => {
    renderUptime([
      {
        categoryName: 'Quiet group',
        monitorMode: 'traffic',
        health: 'unknown',
        statusReason: 'unknown',
        trafficStatus: 'unknown',
        uptime: 0.87,
        avgPingMs: 236,
        latencyKind: 'ttft',
      },
    ])
    expect(await screen.findByText('Quiet group')).toBeTruthy()
    expect(screen.getByText('87.00%')).toBeTruthy()
    expect(screen.getByText('236 ms')).toBeTruthy()
    expect(screen.getByTitle('No data')).toBeTruthy()
    expect(screen.getByText('No current reading')).toBeTruthy()
    expect(screen.queryByText('Healthy')).toBeNull()
  })
})

it('removes the overview reading and offers a retry when a refresh fails', async () => {
  renderUptime([
    { categoryName: 'Traffic', monitorMode: 'traffic', health: 'operational' },
  ])
  await screen.findByText('Healthy')
  vi.mocked(getModelProbeStatus).mockRejectedValueOnce(new Error('Offline'))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Offline')
  expect(screen.queryByText('Healthy')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Healthy')).toBeTruthy()
})

it('discards expired hybrid readings on arrival without losing the historical site rate', async () => {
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
  await screen.findByText('Expired hybrid')
  expect(screen.getByText('Stale data')).toBeTruthy()
  expect(
    screen.queryByText(/Healthy|100.00%|Based on official status/)
  ).toBeNull()
  expect(screen.getByText('96.00%')).toBeTruthy()
})

it('keeps live site readings and explains unavailable official data in the overview', async () => {
  renderUptime([
    {
      categoryName: 'Hybrid',
      monitorMode: 'hybrid',
      statusReason: 'traffic',
      health: 'operational',
      trafficStatus: 'operational',
      trafficDataStatus: 'available',
      officialDataStatus: 'unavailable',
      officialStatus: 'major_outage',
      officialUptime: 0,
    },
  ])
  await screen.findByText('Hybrid')
  expect(screen.getByText('Official status unavailable')).toBeTruthy()
  expect(screen.getByText('Healthy')).toBeTruthy()
  expect(screen.queryByText(/Major outage|0.00%/)).toBeNull()
})

it('replaces expired local health with the live official incident before the next panel refresh', async () => {
  vi.useFakeTimers({ now: 1_800_000_000_000 })
  renderUptime([
    {
      categoryName: 'Hybrid',
      monitorMode: 'hybrid',
      statusReason: 'traffic',
      health: 'operational',
      trafficStatus: 'operational',
      trafficDataStatus: 'available',
      officialStatus: 'major_outage',
      uptime: 1,
      avgPingMs: 345,
      trafficValidUntil: 1_800_000_002,
      validUntil: 1_800_000_010,
      officialValidUntil: 1_800_000_008,
    },
  ])
  await act(() => vi.advanceTimersByTimeAsync(1_999))
  expect(screen.getByText('345 ms')).toBeTruthy()
  expect(screen.getByText('Healthy')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(1))
  expect(screen.queryByText(/Healthy|345 ms|100.00%/)).toBeNull()
  expect(screen.getByText('Official fallback')).toBeTruthy()
  expect(screen.getByText('Major outage')).toBeTruthy()
})
