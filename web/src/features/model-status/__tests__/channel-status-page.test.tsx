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
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ModelProbeGroupResult } from '@/features/model-status/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ModelStatusPage } from '..'

const navigateMock = vi.fn()
const refetchMock = vi.fn()
let mockedGroups: ModelProbeGroupResult[] = []

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [paramKey, val]) =>
          acc.replaceAll(`{{${paramKey}}}`, String(val)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('@/hooks/use-group-display', () => ({
  useGroupDisplay: () => ({
    name: (id: string) => (id === 'gpt_plus' ? 'GPT Plus' : id),
    desc: () => '',
    compare: () => 0,
    groups: [],
  }),
}))

vi.mock('@/features/model-status/hooks/use-model-probe-status', () => ({
  useModelProbeStatus: () => ({
    groups: mockedGroups,
    isLoading: false,
    isFetching: false,
    isError: false,
    error: null,
    refetch: refetchMock,
  }),
}))

vi.mock('@/lib/lobe-icon', () => ({
  getLobeIcon: (name: string) => <span data-testid={`icon-${name}`} />,
}))

const SAMPLE_GROUPS: ModelProbeGroupResult[] = [
  {
    groupId: 'gpt_plus',
    categoryName: 'GPT Plus Raw',
    platform: 'openai',
    probeType: 'text',
    probeModel: 'gpt-5.4',
    groupRatio: 0.75,
    status: 1,
    statusLabel: 'up',
    uptime: 0.995,
    avgPingMs: 5530,
    cacheHitRate: 67.3,
    lastCheckedAt: '2026-11-25 03:08:52',
    heartbeats: [{ status: 1, time: '2026-11-25 03:08:52', ping: 5530 }],
  },
  {
    groupId: 'claude_pro',
    categoryName: 'Claude Pro',
    platform: 'anthropic',
    probeType: 'image',
    probeModel: 'claude-img-1',
    groupRatio: 0.25,
    status: 2,
    statusLabel: 'degraded',
    uptime: 0.91,
    avgPingMs: 420,
    cacheHitRate: null,
    lastCheckedAt: '2026-11-25 03:08:55',
    heartbeats: [{ status: 0, time: '2026-11-25 03:08:55', ping: 420 }],
  },
]

describe('ModelStatusPage (Channel Status redesign)', () => {
  beforeEach(() => {
    mockedGroups = SAMPLE_GROUPS
    navigateMock.mockReset()
    refetchMock.mockReset()
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'member',
      role: ROLE.USER,
    })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset('complete')
  })

  it('renders channel cards, platform filters, KPIs, and navigates to /keys with group pre-selection', () => {
    render(<ModelStatusPage />)

    expect(screen.getByText('Channel Status')).toBeTruthy()
    expect(screen.getByText('Partial outage')).toBeTruthy()
    expect(screen.getByText('Abnormal')).toBeTruthy()
    expect(screen.getByText('GPT Plus')).toBeTruthy()
    expect(screen.getByText('Claude Pro')).toBeTruthy()
    expect(screen.getByText('5.53s')).toBeTruthy()
    expect(screen.getByText('420ms')).toBeTruthy()
    expect(screen.getByText('99.50%')).toBeTruthy()
    expect(screen.queryByText('67.30%')).toBeNull()
    expect(screen.queryByText('Cache hit rate')).toBeNull()
    expect(screen.queryByRole('button', { name: /Cache hit rate/i })).toBeNull()
    expect(screen.getByText('Multiplier x0.75')).toBeTruthy()
    expect(screen.getByText('Image')).toBeTruthy()

    // Filter to OpenAI only
    fireEvent.click(screen.getByRole('button', { name: /OpenAI/i }))
    expect(screen.getByText('GPT Plus')).toBeTruthy()
    expect(screen.queryByText('Claude Pro')).toBeNull()
    expect(screen.getByText('Partial outage')).toBeTruthy()

    // Click Create API Key on GPT Plus card
    fireEvent.click(screen.getByRole('button', { name: /Create API Key/i }))
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/keys',
      search: { create: '1', group: 'gpt_plus' },
    })
  })

  it('shows a neutral dash beside an unsampled group and an inconclusive summary', () => {
    mockedGroups = [
      SAMPLE_GROUPS[0],
      { categoryName: 'Untested', status: -1, uptime: null },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText('Insufficient probe data')).toBeTruthy()
    expect(screen.getByTitle('No data').textContent).toBe('—')
    expect(screen.queryByText('Unknown')).toBeNull()
  })

  it('hides Create API Key button for pure site owners and site staff', () => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'owner',
      role: ROLE.USER,
      adty_site_owner: true,
    })
    const { rerender } = render(<ModelStatusPage />)
    expect(screen.queryByRole('button', { name: /Create API Key/i })).toBeNull()

    useAuthStore.getState().auth.setUser({
      id: 3,
      username: 'staff',
      role: ROLE.USER,
      staff_site_id: 9,
    })
    rerender(<ModelStatusPage />)
    expect(screen.queryByRole('button', { name: /Create API Key/i })).toBeNull()
  })

  it('supports auto-refresh interval switching to Off and manual refresh', () => {
    render(<ModelStatusPage />)

    expect(screen.getByText('60s', { selector: 'span' })).toBeTruthy()

    fireEvent.change(screen.getByLabelText('Auto-refresh'), {
      target: { value: '0' },
    })
    expect(screen.queryByText('60s', { selector: 'span' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(refetchMock).toHaveBeenCalledTimes(1)
  })

  it('toggles sort direction when clicking the active sort pill', () => {
    render(<ModelStatusPage />)

    const ratioSort = screen.getByRole('button', { name: /Multiplier/i })
    expect(ratioSort.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(ratioSort)
    expect(ratioSort.getAttribute('aria-pressed')).toBe('true')
    expect(ratioSort.textContent).toContain('Low to high')

    fireEvent.click(ratioSort)
    expect(ratioSort.textContent).toContain('High to low')

    const statusSort = screen.getByRole('button', { name: /Status/i })
    fireEvent.click(statusSort)
    expect(statusSort.getAttribute('aria-pressed')).toBe('true')
    expect(statusSort.textContent).toContain('Healthy first')

    fireEvent.click(statusSort)
    expect(statusSort.textContent).toContain('Issues first')
  })

  it('labels active probe ratios separately from site request success rates', () => {
    mockedGroups = [
      {
        categoryName: 'Paid probe',
        monitorMode: 'active',
        statusReason: 'active',
        health: 'operational',
        activeDataStatus: 'available',
        uptime: 0.995,
        avgPingMs: 54,
      },
      {
        categoryName: 'Site traffic',
        monitorMode: 'traffic',
        statusReason: 'traffic',
        health: 'operational',
        trafficStatus: 'operational',
        trafficDataStatus: 'available',
        uptime: 0.999,
        avgPingMs: 120,
      },
    ]
    render(<ModelStatusPage />)

    const probeCard = screen.getByRole('heading', { name: 'Paid probe' }).closest<HTMLElement>('[data-slot=card]')
    const trafficCard = screen
      .getByText('Site traffic')
      .closest<HTMLElement>('[data-slot=card]')
    expect(probeCard).not.toBeNull()
    expect(trafficCard).not.toBeNull()
    expect(within(probeCard!).getByText('Probe success rate')).toBeTruthy()
    expect(within(trafficCard!).getByText('Success rate')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Refresh' }).getAttribute('title'))
      .toBe(
        'Refresh reloads collected readings; official status updates on its configured schedule.'
      )
  })

  it('filters dynamic vendors by their literal name without changing the summary', () => {
    mockedGroups = [
      SAMPLE_GROUPS[0],
      {
        categoryName: 'Custom',
        platform: 'all',
        monitorMode: 'official',
        health: 'major_outage',
        officialStatus: 'major_outage',
        officialName: 'Vendor API',
        officialUptime: 0.875,
        officialPeriod: '90d',
      },
    ]
    render(<ModelStatusPage />)
    fireEvent.click(screen.getByRole('button', { name: /^all\s*1$/ }))
    expect(screen.queryByText('GPT Plus')).toBeNull()
    expect(screen.getByText('Partial outage')).toBeTruthy()
    expect(screen.getByText('Official uptime')).toBeTruthy()
    expect(screen.getByText('87.50%')).toBeTruthy()
    expect(screen.getByText(/90d/)).toBeTruthy()
    expect(screen.getByText('Vendor API')).toBeTruthy()
    expect(
      screen.queryByText('Success rate', { selector: '[data-slot=card] span' })
    ).toBeNull()
  })

  it('preserves missing hours between different sources and exposes each hour by keyboard', () => {
    mockedGroups = [
      {
        categoryName: 'Hybrid',
        monitorMode: 'hybrid',
        statusReason: 'traffic',
        health: 'major_outage',
        trafficScope: 'group',
        trafficStatus: 'major_outage',
        officialStatus: 'operational',
        officialName: 'Provider',
        officialUptime: 0.999,
        officialPeriod: '30d',
        uptime: 0.05,
        latencyKind: 'ttft',
        avgPingMs: 150,
        heartbeats: [
          {
            status: 1,
            time: '2026-12-12T08:27:00Z',
            ping: null,
            health: 'operational',
            source: 'official',
          },
          {
            status: -1,
            time: '2026-12-12T09:27:00Z',
            ping: null,
            health: 'unknown',
            source: 'unknown',
          },
          {
            status: 0,
            time: '2026-12-12T10:27:00Z',
            ping: 150,
            health: 'degraded',
            source: 'traffic',
          },
        ],
      },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText(/Based on site traffic/i)).toBeTruthy()
    expect(screen.getByText('Healthy')).toBeTruthy()
    expect(screen.getByText('99.90%')).toBeTruthy()
    expect(screen.getByText('5.00%')).toBeTruthy()
    expect(screen.getByText('Average TTFT')).toBeTruthy()
    const hours = within(
      screen.getByRole('group', { name: '24h heartbeat history' })
    ).getAllByRole('img')
    expect(hours).toHaveLength(24)
    expect(hours[21].getAttribute('aria-label')).toMatch(
      /15:27–16:27.*Official.*Healthy/
    )
    expect(hours[22].getAttribute('aria-label')).toMatch(/16:27–17:27.*No data/)
    expect(hours[23].getAttribute('aria-label')).toMatch(
      /17:27–18:27.*Site traffic.*Some failures, up to 20%.*150ms/
    )
    expect(hours[23].tabIndex).toBe(0)
    fireEvent.keyDown(hours[23], { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(hours[22])
  })

  it.each([
    ['response', 'Average response time'],
    ['image', 'Average image time'],
    ['task', 'Average task time'],
    ['mixed', 'Average duration (mixed)'],
  ] as const)(
    'labels %s timings without claiming TTFT',
    (latencyKind, label) => {
      mockedGroups = [
        {
          categoryName: 'Timing',
          monitorMode: 'traffic',
          trafficScope: 'model',
          health: 'operational',
          latencyKind,
          avgPingMs: 180,
          uptime: 1,
        },
      ]
      render(<ModelStatusPage />)
      expect(screen.getByText(label)).toBeTruthy()
      expect(screen.getByText(/Site traffic.*model/i)).toBeTruthy()
      expect(screen.getByText('180ms')).toBeTruthy()
    }
  )

  it('keeps 24h metrics when there is no live traffic and the official status wins', () => {
    mockedGroups = [
      {
        categoryName: 'Quiet group',
        monitorMode: 'hybrid',
        trafficScope: 'group',
        health: 'maintenance',
        statusReason: 'official',
        officialStatus: 'maintenance',
        trafficStatus: 'unknown',
        uptime: 0.92,
        avgPingMs: 302,
        latencyKind: 'response',
      },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText('92.00%')).toBeTruthy()
    expect(screen.getByText('302ms')).toBeTruthy()
    expect(screen.getByText('Based on official status')).toBeTruthy()
    expect(screen.getByText('No current reading')).toBeTruthy()
    expect(screen.queryByText('No samples')).toBeNull()
  })

  it('shows a traffic incident even if the group lacks enough 24h samples', () => {
    const probeModel = 'a-very-long-model-name-for-a-narrow-device'
    mockedGroups = [
      {
        categoryName: 'Small group',
        probeModel,
        monitorMode: 'hybrid',
        trafficScope: 'model',
        health: 'degraded',
        statusReason: 'traffic',
        officialStatus: 'unknown',
        trafficStatus: 'degraded',
        uptime: null,
        avgPingMs: null,
        officialUptime: 0,
      },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByTitle(probeModel).classList.contains('truncate')).toBe(
      true
    )
    expect(screen.getByText('Based on site traffic')).toBeTruthy()
    expect(screen.getByText('Insufficient 24h samples')).toBeTruthy()
    expect(screen.getByText('No data')).toBeTruthy()
    expect(screen.queryByText(/%|^Healthy$/)).toBeNull()
  })

  it.each([
    ['disabled', 'Site traffic monitoring is off'],
    ['unavailable', 'Traffic statistics unavailable'],
    ['no_data', 'No site requests in the last 24h'],
    ['insufficient_samples', 'Insufficient 24h samples'],
  ] as const)(
    'explains the official fallback when traffic is %s',
    (trafficDataStatus, reason) => {
      mockedGroups = [
        {
          categoryName: 'Hybrid',
          monitorMode: 'hybrid',
          statusReason: 'official',
          health: 'operational',
          officialStatus: 'operational',
          trafficDataStatus,
        },
      ]
      render(<ModelStatusPage />)
      expect(screen.getByText('Official fallback')).toBeTruthy()
      const current = screen.getByRole('status', { name: 'Current status' })
      expect(current.textContent).toContain('Healthy')
      expect(current.querySelector('.text-success')).toBeNull()
      expect(screen.getByText(reason)).toBeTruthy()
      expect(screen.queryByText('All operational')).toBeNull()
    }
  )

  it.each([
    ['disabled', 'Official monitoring is off', 'Active probes are off'],
    ['no_data', 'No official reading yet', 'No probe result yet'],
    ['unavailable', 'Official status unavailable', 'Probe results unavailable'],
  ] as const)(
    'explains %s for official and active monitoring without showing cached success',
    (state, official, active) => {
      mockedGroups = [
        {
          categoryName: 'Vendor',
          monitorMode: 'official',
          officialDataStatus: state,
          health: 'operational',
          officialStatus: 'operational',
          officialUptime: 1,
        },
        {
          categoryName: 'Paid',
          monitorMode: 'active',
          activeDataStatus: state,
          health: 'operational',
          uptime: 1,
          avgPingMs: 54,
        },
      ]
      render(<ModelStatusPage />)
      expect(screen.getByText(official)).toBeTruthy()
      expect(screen.getByText(active)).toBeTruthy()
      expect(
        screen.queryByText(/^Healthy$|All operational|100.00%|54ms/)
      ).toBeNull()
    }
  )

  it('explains the live window separately from the last hour and its failure rate', async () => {
    mockedGroups = [
      {
        categoryName: 'Recovered',
        monitorMode: 'traffic',
        statusReason: 'traffic',
        health: 'operational',
        trafficDataStatus: 'available',
        uptime: 0.96,
        heartbeats: [
          {
            time: '2026-12-11T12:00:00Z',
            status: 0,
            source: 'traffic',
            health: 'degraded',
            ping: null,
          },
        ],
      },
    ]
    render(<ModelStatusPage />)
    const current = screen.getByRole('status', { name: 'Current status' })
    act(() => current.focus())
    expect(await screen.findByText(/10 minutes.*consecutive/i)).toBeTruthy()
    const hour = screen.getByRole('img', { name: /Site traffic.*20%/ })
    act(() => hour.focus())
    expect(
      (await screen.findByText(/Site traffic.*20%/)).textContent
    ).toContain('Hourly history')
    expect(screen.queryByText('Now')).toBeNull()
  })

  it('shows only server-confirmed incidents for sparse site traffic', () => {
    mockedGroups = [
      {
        categoryName: 'Small group',
        monitorMode: 'traffic',
        health: 'unknown',
        trafficDataStatus: 'insufficient_samples',
        heartbeats: [
          {
            time: '2026-12-11T11:00:00Z',
            status: -1,
            source: 'unknown',
            health: 'unknown',
            ping: null,
          },
          {
            time: '2026-12-11T12:00:00Z',
            status: 0,
            source: 'traffic',
            health: 'major_outage',
            ping: null,
          },
        ],
      },
    ]
    render(<ModelStatusPage />)
    const bars = screen.getAllByRole('img')
    expect(bars[22].getAttribute('aria-label')).toContain('No data')
    expect(bars[23].getAttribute('aria-label')).toMatch(/failure threshold/i)
    expect(screen.queryByText('Major outage')).toBeNull()
  })

  it('keeps a failed check in hourly history after the primary model recovers', () => {
    mockedGroups = [
      {
        categoryName: 'Legacy',
        status: 1,
        heartbeats: [
          { time: '2026-12-11T11:30:00Z', status: 0, ping: null },
          { time: '2026-12-11T12:00:00Z', status: 1, ping: 100 },
        ],
      },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText('Healthy')).toBeTruthy()
    expect(
      screen.getByRole('img', { name: /Active probe.*Over 20%.*100ms/ })
    ).toBeTruthy()
  })
})
