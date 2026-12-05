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
import { cleanup, render, screen } from '@testing-library/react'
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
})
