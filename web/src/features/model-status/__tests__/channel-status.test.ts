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
import { describe, expect, it } from 'vitest'

import type { ModelProbeGroupResult } from '@/features/model-status/api'

import {
  computeAggregateHealth,
  formatGroupRatio,
  formatLatency,
  formatSuccessRate,
  getSuccessRateToneClass,
  inferChannelPlatform,
  resolveChannelCard,
  sortChannelCards,
} from '../lib/channel-status'

describe('channel-status helpers', () => {
  it('formats latency, success rate, and group ratio consistently', () => {
    expect(formatLatency(null)).toBe('—')
    expect(formatLatency(420.4)).toBe('420ms')
    expect(formatLatency(5532)).toBe('5.53s')

    expect(formatSuccessRate(null)).toBe('—')
    expect(formatSuccessRate(0.995)).toBe('99.50%')
    expect(formatSuccessRate(1.2)).toBe('100.00%')

    expect(formatGroupRatio(0.75)).toBe('0.75')
    expect(formatGroupRatio(1e-8)).toBe('0.00000001')
    expect(formatGroupRatio(0.0400001)).toBe('0.04')
  })

  it('maps success rate thresholds to semantic color classes', () => {
    expect(getSuccessRateToneClass(null)).toBe('text-muted-foreground')
    expect(getSuccessRateToneClass(0.95)).toBe('text-success')
    expect(getSuccessRateToneClass(0.88)).toBe('text-warning')
    expect(getSuccessRateToneClass(0.79)).toBe('text-destructive')
  })

  it('infers known platforms when backend omits explicit platform field', () => {
    expect(inferChannelPlatform('claude-sonnet-4-5', 'Claude Pro')).toBe(
      'anthropic'
    )
    expect(inferChannelPlatform('gpt-5.4', 'GPT Plus')).toBe('openai')
    expect(inferChannelPlatform('gemini-2.5-pro', 'Gemini')).toBe('gemini')
    expect(inferChannelPlatform('glm-4.5', 'Zhipu')).toBe('zhipu')
    expect(inferChannelPlatform('deepseek-r1', 'DeepSeek')).toBe('deepseek')
    expect(inferChannelPlatform('kimi-k2', 'Moonshot')).toBe('moonshot')
    expect(inferChannelPlatform('grok-4', 'xAI')).toBe('xai')
    expect(inferChannelPlatform('gpt-4o', 'Azure East')).toBe('azure')
    expect(inferChannelPlatform('custom-model', 'Custom')).toBe('other')
  })

  it('normalizes group cards and never marks empty no-sample groups as up', () => {
    const emptyGroup: ModelProbeGroupResult = {
      groupId: 'grp_empty',
      categoryName: 'Empty Group',
      status: 1,
      statusLabel: 'up',
      uptime: null,
      heartbeats: [],
    }
    const card = resolveChannelCard(emptyGroup, 0, (id) =>
      id === 'grp_empty' ? 'Localized Empty' : id
    )
    expect(card.displayName).toBe('Localized Empty')
    expect(card.status).toBe('unknown')
  })

  it('uses the latest binary result from the primary probe in older responses', () => {
    const secondary = {
      name: 'secondary',
      uptime: 1,
      status: 1,
      heartbeats: [{ status: 1, time: '2026-11-25T03:03:00Z', ping: 20 }],
    }
    const primary = {
      name: 'primary',
      uptime: 0.99,
      status: 2,
      heartbeats: [
        { status: 1, time: '2026-11-25T03:00:00Z', ping: 20 },
        { status: 0, time: '2026-11-25T03:01:00Z', ping: null },
        { status: 2, time: '2026-11-25T03:02:00Z', ping: null },
      ],
    }
    const group: ModelProbeGroupResult = {
      categoryName: 'Group',
      probeModel: 'primary',
      statusLabel: 'degraded',
      monitors: [secondary, primary],
    }
    expect(resolveChannelCard(group, 0, (id) => id)).toMatchObject({
      status: 'down',
      uptime: 0.99,
      lastCheckedAt: '2026-11-25T03:01:00Z',
    })
    expect(
      resolveChannelCard({ ...group, monitors: [secondary] }, 0, (id) => id)
    ).toMatchObject({
      status: 'unknown',
      uptime: null,
    })
    expect(
      resolveChannelCard(
        {
          categoryName: 'Group',
          status: -1,
          statusLabel: 'unknown',
          uptime: null,
          monitors: [secondary],
        },
        0,
        (id) => id
      )
    ).toMatchObject({
      status: 'unknown',
      uptime: null,
      heartbeats: [],
    })
  })

  it.each([
    [[], 'unknown'],
    [[-1], 'unknown'],
    [[1, -1], 'unknown'],
    [[0, -1], 'partial'],
    [[1, 1], 'operational'],
    [[0, 0], 'disrupted'],
    [[1, 0], 'partial'],
    [[1, 0, -1], 'partial'],
  ] as const)('summarizes probe results %j as %s', (results, expected) => {
    const cards = results.map((status, index) =>
      resolveChannelCard(
        {
          categoryName: String(index),
          heartbeats: [{ status, time: '2026-11-25T03:00:00Z', ping: null }],
        },
        index,
        (id) => id
      )
    )
    expect(computeAggregateHealth(cards)).toBe(expected)
  })

  it('sorts channel cards with nulls placed last in both directions', () => {
    const groups: ModelProbeGroupResult[] = [
      {
        groupId: 'a',
        categoryName: 'A',
        platform: 'openai',
        groupRatio: 0.3,
        uptime: 0.99,
        avgPingMs: 5000,
        cacheHitRate: null,
        statusLabel: 'up',
        heartbeats: [{ status: 1, time: '2026-11-25 03:00:00', ping: 5000 }],
      },
      {
        groupId: 'b',
        categoryName: 'B',
        platform: 'openai',
        groupRatio: 0.04,
        uptime: 0.85,
        avgPingMs: null,
        cacheHitRate: 72.5,
        statusLabel: 'degraded',
        heartbeats: [],
      },
      {
        groupId: 'c',
        categoryName: 'C',
        platform: 'openai',
        groupRatio: null,
        uptime: 0.5,
        avgPingMs: 1200,
        cacheHitRate: 40,
        statusLabel: 'down',
        heartbeats: [{ status: 0, time: '2026-11-25 03:00:00', ping: null }],
      },
    ]
    const cards = groups.map((g, i) => resolveChannelCard(g, i, (id) => id))

    expect(
      sortChannelCards(cards, 'ratio', 'asc').map((c) => c.groupId)
    ).toEqual(['b', 'a', 'c'])
    expect(
      sortChannelCards(cards, 'ratio', 'desc').map((c) => c.groupId)
    ).toEqual(['a', 'b', 'c'])
    expect(
      sortChannelCards(cards, 'avgPingMs', 'asc').map((c) => c.groupId)
    ).toEqual(['c', 'a', 'b'])
    expect(
      sortChannelCards(cards, 'avgPingMs', 'desc').map((c) => c.groupId)
    ).toEqual(['a', 'c', 'b'])
    expect(
      sortChannelCards(cards, 'status', 'asc').map((c) => c.groupId)
    ).toEqual(['a', 'c', 'b'])
    expect(
      sortChannelCards(cards, 'status', 'desc').map((c) => c.groupId)
    ).toEqual(['c', 'a', 'b'])
  })
})

describe('group monitoring', () => {
  function card(group: Partial<ModelProbeGroupResult>, index = 0) {
    return resolveChannelCard(
      { categoryName: 'Channel', ...group },
      index,
      () => '—'
    )
  }

  it('keeps a group snapshot separate from hourly history and legacy primary data', () => {
    const result = card({
      groupId: 'group',
      platform: 'NewVendor',
      probeModel: 'gpt-test',
      monitorMode: 'hybrid',
      health: 'degraded',
      statusReason: 'traffic',
      officialStatus: 'operational',
      officialUptime: 1,
      trafficStatus: 'degraded',
      uptime: 0.89,
      avgPingMs: null,
      lastCheckedAt: '2026-12-11T12:56:00Z',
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
          status: 1,
          source: 'official',
          health: 'operational',
          ping: null,
        },
      ],
      monitors: [{ name: 'gpt-test', status: 1, uptime: 1 }],
    })
    expect(result).toMatchObject({
      displayName: 'Channel',
      platform: 'NewVendor',
      health: 'degraded',
      uptime: 0.89,
      avgPingMs: null,
      officialUptime: 1,
      lastCheckedAt: '2026-12-11T12:56:00Z',
    })
    expect(result.heartbeats.map((hour) => hour.health)).toEqual([
      'unknown',
      'operational',
    ])
  })

  it.each(['unknown', 'stale'] as const)(
    'hides %s official percentages and ignores old green status',
    (health) => {
      const result = card({
        monitorMode: 'official',
        status: 1,
        health,
        officialStatus: health,
        officialUptime: 0,
        uptime: 1,
        avgPingMs: 250,
        heartbeats: [
          {
            status: 1,
            time: '2026-12-12T12:00:00Z',
            source: 'official',
            health,
            ping: null,
          },
        ],
      })
      expect(result).toMatchObject({
        health,
        status: 'unknown',
        officialUptime: null,
        uptime: null,
        avgPingMs: null,
      })
      expect(computeAggregateHealth([result])).toBe('unknown')
    }
  )

  it('does not rank official uptime as local success and preserves a real zero for failed traffic', () => {
    const cards = [
      card(
        {
          monitorMode: 'official',
          officialStatus: 'operational',
          officialUptime: 1,
        },
        0
      ),
      card({ monitorMode: 'traffic', health: 'major_outage', uptime: 0 }, 1),
      card(
        {
          monitorMode: 'hybrid',
          health: 'operational',
          officialStatus: 'operational',
          trafficStatus: 'unknown',
          uptime: null,
          avgPingMs: null,
        },
        2
      ),
    ]
    expect(cards.map((c) => c.uptime)).toEqual([null, 0, null])
    for (const direction of ['asc', 'desc'] as const) {
      expect(
        sortChannelCards(cards, 'uptime', direction).map((c) => c.index)
      ).toEqual([1, 0, 2])
    }
  })

  it('orders incidents by severity and leaves stale and unknown groups last in both directions', () => {
    const states = [
      'stale',
      'major_outage',
      'degraded',
      'unknown',
      'partial_outage',
      'operational',
      'maintenance',
    ] as const
    const cards = states.map((health, i) =>
      card({ monitorMode: 'official', health, officialStatus: health }, i)
    )
    expect(
      sortChannelCards(cards, 'status', 'asc').map((c) => c.index)
    ).toEqual([5, 2, 6, 4, 1, 0, 3])
    expect(
      sortChannelCards(cards, 'status', 'desc').map((c) => c.index)
    ).toEqual([1, 4, 6, 2, 5, 0, 3])
    expect(computeAggregateHealth([cards[0], cards[5]])).toBe('unknown')
    expect(computeAggregateHealth([cards[2], cards[5]])).toBe('partial')
    expect(computeAggregateHealth([cards[6]])).toBe('maintenance')
  })

  it('sorts a quiet group by its valid 24h figures without counting it as operational', () => {
    const quiet = card({
      monitorMode: 'traffic',
      health: 'unknown',
      trafficStatus: 'unknown',
      statusReason: 'unknown',
      uptime: 1,
      avgPingMs: 110,
    })
    const busy = card(
      {
        monitorMode: 'traffic',
        health: 'operational',
        trafficStatus: 'operational',
        uptime: 0.98,
        avgPingMs: 200,
      },
      1
    )
    const cards = [busy, quiet]
    expect(sortChannelCards(cards, 'uptime', 'desc')[0]).toBe(quiet)
    expect(sortChannelCards(cards, 'avgPingMs', 'asc')[0]).toBe(quiet)
    expect(sortChannelCards(cards, 'status', 'desc')[0]).toBe(busy)
    expect(computeAggregateHealth(cards)).toBe('unknown')
  })
  it.each([
    'disabled',
    'unavailable',
    'no_data',
    'insufficient_samples',
  ] as const)(
    'does not reuse a success or local metrics when traffic data is %s',
    (trafficDataStatus) => {
      const result = card({
        monitorMode: 'traffic',
        health: 'operational',
        statusReason: 'traffic',
        trafficDataStatus,
        uptime: 1,
        avgPingMs: 30,
      })
      expect(result).toMatchObject({
        health: 'unknown',
        trafficStatus: 'unknown',
        status: 'unknown',
        uptime: null,
        avgPingMs: null,
      })
    }
  )

  it('preserves a confirmed incident below the 24h minimum even with a healthy official source', () => {
    const result = card({
      monitorMode: 'hybrid',
      health: 'degraded',
      statusReason: 'traffic',
      trafficStatus: 'degraded',
      trafficDataStatus: 'insufficient_samples',
      officialStatus: 'operational',
    })
    expect(result).toMatchObject({
      health: 'degraded',
      status: 'down',
      uptime: null,
    })
  })

  it('never infers a live active check from 24h uptime alone', () => {
    expect(card({ monitorMode: 'active', status: 1, uptime: 1 }).health).toBe(
      'unknown'
    )
  })
})
