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
    monitorMode: 'hybrid',
    officialStatus: 'operational',
    officialCheckedAt: '2026-11-25T02:00:00Z',
    statusReason: 'traffic',
    health: 'major_outage',
    trafficDataStatus: 'available',
    status: 1,
    statusLabel: 'up',
    uptime: 0.995,
    avgPingMs: 5530,
    cacheHitRate: 67.3,
    lastCheckedAt: '2026-11-25T02:09:00Z',
    heartbeats: [{ status: 1, time: '2026-11-25 03:08:52', ping: 5530 }],
  },
  {
    groupId: 'claude_pro',
    categoryName: 'Claude Pro',
    platform: 'anthropic',
    probeType: 'image',
    probeModel: 'claude-img-1',
    groupRatio: 0.25,
    monitorMode: 'traffic',
    trafficStatus: 'degraded',
    health: 'degraded',
    trafficDataStatus: 'available',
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
    vi.useRealTimers()
    useAuthStore.getState().auth.reset('complete')
  })

  it('renders channel cards, platform filters, KPIs, and navigates to /keys with group pre-selection', () => {
    render(<ModelStatusPage />)

    expect(screen.getByText('Channel Status')).toBeTruthy()
    expect(screen.getByText('Some groups affected')).toBeTruthy()
    expect(
      screen.getByRole('status', { name: 'Site traffic' }).textContent
    ).toContain('Degraded')
    expect(screen.getByText('Degraded')).toBeTruthy()
    expect(screen.getByText('GPT Plus')).toBeTruthy()
    expect(screen.getByText('Claude Pro')).toBeTruthy()
    expect(screen.getByText('Running normally')).toBeTruthy()
    expect(screen.getByText('gpt-5.4')).toBeTruthy()
    expect(screen.getByText('5.53s')).toBeTruthy()
    expect(screen.getByText('420ms')).toBeTruthy()
    expect(screen.getByText('99.50%')).toBeTruthy()
    expect(screen.getByText('91.00%')).toBeTruthy()
    expect(screen.getByText('Multiplier x0.75')).toBeTruthy()
    expect(screen.getAllByText('Last check time')).toHaveLength(2)
    expect(screen.getByText('2026-11-25 10:00:00')).toBeTruthy()
    expect(screen.queryByText('2026-11-25 10:09:00')).toBeNull()
    expect(screen.queryByText('67.30%')).toBeNull()
    expect(screen.queryByText('Cache hit rate')).toBeNull()
    expect(
      screen.queryByRole('button', { name: /Cache hit rate|View models/i })
    ).toBeNull()
    const metrics = screen.getAllByRole('definition')
    expect(metrics).toHaveLength(4)
    const grid = screen.getAllByRole('article')[0].parentElement
    expect(grid?.classList).toContain('xl:grid-cols-4')
    expect(grid?.classList).toContain('grid-cols-1')
    expect(metrics[0].closest('dl')?.classList.contains('grid-cols-2')).toBe(
      true
    )

    // Filter to OpenAI only
    fireEvent.click(screen.getByRole('button', { name: /OpenAI/i }))
    expect(screen.getByText('GPT Plus')).toBeTruthy()
    expect(screen.queryByText('Claude Pro')).toBeNull()
    expect(screen.getByText('Some groups affected')).toBeTruthy()

    // Click Create API Key on GPT Plus card
    fireEvent.click(screen.getByRole('button', { name: /Create API Key/i }))
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/keys',
      search: { create: '1', group: 'gpt_plus' },
    })
  })

  it('keeps a missing group neutral without counting it in the summary', () => {
    mockedGroups = [
      SAMPLE_GROUPS[0],
      { categoryName: 'Untested', status: -1, uptime: null },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText('All operational')).toBeTruthy()
    expect(screen.getByText('No data')).toBeTruthy()
    const empty = screen.getByRole('article', { name: 'Untested' })
    expect(
      within(empty)
        .getAllByRole('definition')
        .map((el) => el.textContent)
    ).toEqual(['—', '—'])
    expect(within(empty).getAllByRole('img')).toHaveLength(24)
    expect(screen.queryByText('Unknown')).toBeNull()
  })

  it('offers group creation only for a quoted concrete group, including free groups', () => {
    mockedGroups = [
      { ...SAMPLE_GROUPS[0], groupRatio: 0 },
      { ...SAMPLE_GROUPS[1], groupRatio: null },
      { categoryName: 'Legacy', groupRatio: 1 },
    ]
    render(<ModelStatusPage />)
    const buttons = screen.getAllByRole('button', { name: /Create API Key/i })
    expect(buttons).toHaveLength(1)
    fireEvent.click(buttons[0])
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/keys',
      search: { create: '1', group: 'gpt_plus' },
    })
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
    expect(
      screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
    ).toEqual(['Claude Pro', 'GPT Plus'])
  })

  it('never substitutes vendor uptime or unconfirmed probes for measured data', () => {
    mockedGroups = [
      {
        categoryName: 'Paid',
        monitorMode: 'active',
        status: 1,
        health: 'operational',
        uptime: 0.5,
      },
      {
        categoryName: 'Custom',
        platform: 'all',
        monitorMode: 'official',
        officialStatus: 'major_outage',
        officialUptime: 0.995,
      },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText('No data')).toBeTruthy()
    expect(screen.queryByText(/50\.00%|99\.50%|Running normally/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /^all\s*1$/ }))
    expect(screen.queryByText('Paid')).toBeNull()
    expect(screen.getByText('Service outage')).toBeTruthy()
    expect(screen.getByText('All groups affected')).toBeTruthy()
  })

  it('wraps long model names and retains real zero readings and free groups', () => {
    const probeModel = 'a-very-long-model-name-for-a-narrow-device'
    mockedGroups = [
      {
        ...SAMPLE_GROUPS[0],
        groupId: 'long',
        categoryName: 'Claude-Code-01-with-a-long-suffix-02',
        probeModel,
        uptime: 0,
        groupRatio: 0,
      },
    ]
    render(<ModelStatusPage />)
    expect(
      screen.getByTitle(probeModel).classList.contains('wrap-anywhere')
    ).toBe(true)
    expect(
      screen
        .getByRole('heading', { level: 3 })
        .classList.contains('wrap-anywhere')
    ).toBe(true)
    expect(screen.getByText('0.00%')).toBeTruthy()
    expect(screen.getByText('Multiplier x0')).toBeTruthy()
  })

  it('identifies what is timed and only ranks comparable durations together', () => {
    const sample = SAMPLE_GROUPS[0]
    mockedGroups = [
      {
        ...sample,
        groupId: 'a',
        categoryName: 'Full',
        latencyKind: 'response',
        avgPingMs: 120,
      },
      {
        ...sample,
        groupId: 'b',
        categoryName: 'First B',
        latencyKind: 'ttft',
        avgPingMs: 900,
      },
      {
        ...sample,
        groupId: 'c',
        categoryName: 'First A',
        latencyKind: 'ttft',
        avgPingMs: 20,
      },
      {
        ...sample,
        groupId: 'd',
        categoryName: 'Unavailable',
        latencyKind: 'ttft',
        avgPingMs: null,
      },
      {
        ...sample,
        groupId: 'e',
        categoryName: 'Task',
        latencyKind: 'task',
        avgPingMs: 45,
      },
      {
        ...sample,
        groupId: 'f',
        categoryName: 'Image',
        latencyKind: 'image',
        avgPingMs: 175,
      },
      {
        ...sample,
        groupId: 'g',
        categoryName: 'Probe',
        monitorMode: 'active',
        activeDataStatus: 'available',
        avgPingMs: 50,
      },
    ]
    render(<ModelStatusPage />)
    const sort = screen.getByRole('button', { name: /Average latency/ })
    const order = () =>
      screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
    fireEvent.click(sort)
    expect(order()).toEqual([
      'First A',
      'First B',
      'Full',
      'Image',
      'Task',
      'Probe',
      'Unavailable',
    ])
    fireEvent.click(sort)
    expect(order()).toEqual([
      'First B',
      'First A',
      'Full',
      'Image',
      'Task',
      'Probe',
      'Unavailable',
    ])
    for (const [name, label] of [
      ['First A', 'Average TTFT'],
      ['Full', 'Average response time'],
      ['Task', 'Average task time'],
      ['Image', 'Average image time'],
      ['Probe', 'Average probe time'],
    ]) {
      expect(
        within(screen.getByRole('article', { name })).getAllByRole('term')[0]
          .textContent
      ).toContain(label)
    }
  })

  it('keeps missing metrics last while switching between latency and success rate', () => {
    mockedGroups = [
      { ...SAMPLE_GROUPS[0], trafficDataStatus: 'insufficient_samples' },
      SAMPLE_GROUPS[1],
    ]
    render(<ModelStatusPage />)
    const toolbar = screen.getByRole('group', { name: 'Sort channels' })
    expect(screen.queryByText(/99\.50%|5\.53s/)).toBeNull()
    expect(screen.getByText('Running normally')).toBeTruthy()
    for (const name of [/Average latency/, /Success rate/]) {
      const sort = within(toolbar).getByRole('button', { name })
      for (const direction of ['asc', 'desc']) {
        fireEvent.click(sort)
        expect(
          screen
            .getAllByRole('heading', { level: 3 })
            .map((h) => h.textContent),
          direction
        ).toEqual(['Claude Pro', 'GPT Plus'])
      }
    }
  })

  it('shows the 24 hourly slots in order and exposes the selected hour by keyboard', () => {
    mockedGroups = [
      {
        ...SAMPLE_GROUPS[0],
        heartbeats: [
          {
            status: 0,
            time: '2026-12-15T09:00:00Z',
            ping: null,
            health: 'major_outage',
          },
          {
            status: 1,
            time: '2026-12-15T10:00:00Z',
            ping: 420,
            health: 'operational',
          },
        ],
      },
    ]
    render(<ModelStatusPage />)
    const timeline = screen.getByRole('group', {
      name: '24h heartbeat history',
    })
    const slots = within(timeline).getAllByRole('img')
    expect(slots).toHaveLength(24)
    expect(screen.queryByText('Now')).toBeNull()
    expect(screen.getByText('12-15 18:00')).toBeTruthy()
    expect(screen.getByText('12-14 18:00')).toBeTruthy()
    expect(slots[0].getAttribute('aria-label')).toContain('No data')
    expect(slots[23].getAttribute('aria-label')).toContain('Healthy')
    expect(slots[23].tabIndex).toBe(0)
    fireEvent.keyDown(slots[23], { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(slots[22])
    expect(slots[22].getAttribute('aria-label')).toContain('Service outage')
  })
})
