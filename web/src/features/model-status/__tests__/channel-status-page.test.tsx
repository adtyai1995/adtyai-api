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
import {
  currentMonitorHour,
  simulatedUptime,
} from '@/features/model-status/lib/channel-monitoring'
import { formatSuccessRate } from '@/features/model-status/lib/channel-status'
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
    health: 'major_outage',
    trafficDataStatus: 'available',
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
    monitorMode: 'hybrid',
    officialStatus: 'degraded',
    health: 'operational',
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
    const fixedNow = new Date('2026-12-15T10:00:00Z').getTime()
    vi.useFakeTimers({ now: fixedNow })
    const hour = currentMonitorHour(fixedNow)
    const gptRate = formatSuccessRate(simulatedUptime('gpt_plus', hour))
    render(<ModelStatusPage />)

    expect(screen.getByText('Channel Status')).toBeTruthy()
    expect(screen.getByText('Provider issues')).toBeTruthy()
    expect(screen.getByText('Degraded')).toBeTruthy()
    expect(screen.getByText('GPT Plus')).toBeTruthy()
    expect(screen.getByText('Claude Pro')).toBeTruthy()
    expect(screen.getByText('Running normally')).toBeTruthy()
    expect(screen.getAllByText('Monitored model')).toHaveLength(2)
    expect(screen.getByText('gpt-5.4')).toBeTruthy()
    expect(
      screen.queryByText(
        /5.53s|420ms|Average latency|Hourly history|Last updated|Last check time|Image/
      )
    ).toBeNull()
    expect(screen.queryByRole('img')).toBeNull()
    expect(screen.getByText(gptRate)).toBeTruthy()
    expect(screen.queryByText('99.50%')).toBeNull()
    expect(screen.queryByText('91.00%')).toBeNull()
    expect(screen.queryByText('67.30%')).toBeNull()
    expect(screen.queryByText('Cache hit rate')).toBeNull()
    expect(screen.queryByRole('button', { name: /Cache hit rate/i })).toBeNull()
    expect(screen.getByText('0.75×')).toBeTruthy()
    expect(
      screen.getByRole('group', { name: 'Sort channels' }).textContent
    ).not.toContain('Average latency')

    // Filter to OpenAI only
    fireEvent.click(screen.getByRole('button', { name: /OpenAI/i }))
    expect(screen.getByText('GPT Plus')).toBeTruthy()
    expect(screen.queryByText('Claude Pro')).toBeNull()
    expect(screen.getByText('Provider issues')).toBeTruthy()

    // Click Create API Key on GPT Plus card
    fireEvent.click(screen.getByRole('button', { name: /Create API Key/i }))
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/keys',
      search: { create: '1', group: 'gpt_plus' },
    })
  })

  it('shows a neutral dash beside missing metadata and an inconclusive summary', () => {
    mockedGroups = [
      SAMPLE_GROUPS[0],
      { categoryName: 'Untested', status: -1, uptime: null },
    ]
    render(<ModelStatusPage />)
    expect(screen.getByText('Incomplete provider data')).toBeTruthy()
    expect(screen.getByText('No data')).toBeTruthy()
    expect(screen.getAllByText('—')).toHaveLength(2)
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

  it('does not display active probes or vendor availability as status or success rates', () => {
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
    expect(screen.getByText('Provider issues')).toBeTruthy()
  })

  it('keeps long models contained and uses the plain Success rate label without simulated or group suffixes', () => {
    const fixedNow = new Date('2026-12-15T10:00:00Z').getTime()
    vi.useFakeTimers({ now: fixedNow })
    const expectedRate = formatSuccessRate(
      simulatedUptime('long', currentMonitorHour(fixedNow))
    )
    const probeModel = 'a-very-long-model-name-for-a-narrow-device'
    mockedGroups = [
      {
        ...SAMPLE_GROUPS[0],
        groupId: 'long',
        categoryName: 'Claude-Code-01-with-a-long-suffix-02',
        probeModel,
        trafficScope: 'group',
        uptime: 0,
        groupRatio: 0,
      },
    ]
    render(<ModelStatusPage />)
    const model = screen.getByTitle(probeModel)
    expect(model.classList.contains('wrap-anywhere')).toBe(true)
    const heading = screen.getByRole('heading', {
      name: 'Claude-Code-01-with-a-long-suffix-02',
    })
    expect(heading.classList.contains('wrap-anywhere')).toBe(true)
    expect(model.textContent).toBe(probeModel)
    const rate = screen.getByText('Success rate')
    expect(rate.tagName).toBe('DT')
    expect(rate.title).toBe('')
    expect(rate.getAttribute('aria-label')).toBeNull()
    expect(screen.queryByText(/Group success rate|Simulated/i)).toBeNull()
    expect(screen.getByText(expectedRate)).toBeTruthy()
    expect(screen.queryByText('0.00%')).toBeNull()
    expect(screen.getByText('0×')).toBeTruthy()
  })

  it('keeps official status independent and shows hourly success rates even when samples are insufficient', () => {
    const fixedNow = new Date('2026-12-15T10:00:00Z').getTime()
    vi.useFakeTimers({ now: fixedNow })
    const hour = currentMonitorHour(fixedNow)
    mockedGroups = [
      { ...SAMPLE_GROUPS[0], trafficDataStatus: 'insufficient_samples' },
      {
        ...SAMPLE_GROUPS[1],
        monitorMode: 'traffic',
        officialStatus: undefined,
      },
    ]
    render(<ModelStatusPage />)
    const readings = screen.getAllByRole('status', { name: 'Official status' })
    expect(readings.map((item) => item.textContent)).toEqual([
      'Running normally',
      'No data',
    ])
    expect(
      screen.getByText(formatSuccessRate(simulatedUptime('gpt_plus', hour)))
    ).toBeTruthy()
    expect(
      screen.getByText(formatSuccessRate(simulatedUptime('claude_pro', hour)))
    ).toBeTruthy()
    expect(screen.queryByText('91.00%')).toBeNull()
    expect(screen.queryByText('—')).toBeNull()
    const toolbar = screen.getByRole('group', { name: 'Sort channels' })
    expect(within(toolbar).getByRole('button', { name: /Status/ })).toBeTruthy()
  })
})
