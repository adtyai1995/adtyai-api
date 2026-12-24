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

import { currentMonitorHour, simulatedUptime } from '../lib/channel-monitoring'
import {
  computeAggregateHealth,
  formatGroupRatio,
  formatSuccessRate,
  inferChannelPlatform,
  resolveChannelCard,
  sortChannelCards,
} from '../lib/channel-status'

describe('channel-status helpers', () => {
  it('formats missing, zero and measured success rates and exact group ratios', () => {
    expect(formatSuccessRate(0)).toBe('0.00%')
    expect(formatSuccessRate(null)).toBe('—')
    expect(formatSuccessRate(0.995)).toBe('99.50%')
    expect(formatSuccessRate(1.2)).toBe('100.00%')

    expect(formatGroupRatio(0.75)).toBe('0.75')
    expect(formatGroupRatio(1e-8)).toBe('0.00000001')
    expect(formatGroupRatio(0.0400001)).toBe('0.04')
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

  it('uses the localized name without borrowing model or status from obsolete samples', () => {
    const group: ModelProbeGroupResult = {
      categoryName: 'Raw name',
      groupId: 'a',
      monitorMode: 'hybrid',
      status: 1,
      health: 'operational',
      trafficStatus: 'operational',
      monitors: [{ name: 'old', status: 1, uptime: 1 }],
    }
    expect(resolveChannelCard(group, 0, () => 'Localized')).toMatchObject({
      displayName: 'Localized',
      probeModel: '',
      health: 'unknown',
      uptime: null,
    })
  })

  it('generates deterministic per-group hourly success rates between 98.00% and 99.90%', () => {
    const now = new Date('2026-12-15T10:15:00Z').getTime()
    const hour = currentMonitorHour(now)
    const rate = simulatedUptime('claude_code', hour)
    expect(rate).toBeGreaterThanOrEqual(0.98)
    expect(rate).toBeLessThanOrEqual(0.999)
    expect(simulatedUptime('claude_code', hour)).toBe(rate)
    expect(simulatedUptime('claude_code', hour + 1)).not.toBe(rate)
    expect(formatSuccessRate(rate)).toMatch(/^(98\.\d{2}|99\.(?:[0-8]\d|90))%$/)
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

  it('keeps the official incident separate from measured group performance', () => {
    const result = card({
      monitorMode: 'hybrid',
      platform: 'NewVendor',
      statusReason: 'traffic',
      health: 'operational',
      officialStatus: 'major_outage',
      officialUptime: 0.5,
      trafficDataStatus: 'available',
      uptime: 0.1234,
    })
    expect(result).toMatchObject({
      platform: 'NewVendor',
      health: 'major_outage',
      uptime: 0.1234,
    })
    expect(computeAggregateHealth([result])).toBe('disrupted')
  })

  it('only reuses a legacy hybrid timestamp for a provider reading', () => {
    const lastCheckedAt = '2026-11-25T02:00:00Z'
    const group = { monitorMode: 'hybrid' as const, lastCheckedAt }
    expect(
      card({ ...group, statusReason: 'traffic' }).lastCheckedAt
    ).toBeUndefined()
    expect(card({ ...group, statusReason: 'official' }).lastCheckedAt).toBe(
      lastCheckedAt
    )
  })

  it.each(['disabled', 'unavailable', 'no_data'] as const)(
    'ignores cached official success if the source is %s',
    (officialDataStatus) => {
      const result = card({
        monitorMode: 'hybrid',
        officialDataStatus,
        officialStatus: 'operational',
        trafficDataStatus: 'available',
        uptime: 0,
      })
      expect(result).toMatchObject({
        health: 'unknown',
        uptime: 0,
      })
      expect(computeAggregateHealth([result])).toBeNull()
    }
  )

  it.each([
    'disabled',
    'unavailable',
    'no_data',
    'insufficient_samples',
  ] as const)(
    'keeps official status but suppresses readings when traffic is %s',
    (trafficDataStatus) => {
      const result = card({
        monitorMode: 'hybrid',
        health: 'degraded',
        statusReason: 'traffic',
        trafficDataStatus,
        officialStatus: 'operational',
        uptime: 1,
      })
      expect(result).toMatchObject({
        health: 'operational',
        uptime: null,
      })
      expect(computeAggregateHealth([result])).toBe('operational')
    }
  )

  it('does not use unconfirmed probes or provider uptime as traffic statistics', () => {
    for (const monitorMode of ['active', 'official', undefined] as const) {
      expect(
        card({
          monitorMode,
          uptime: 1,
          officialUptime: 1,
          health: 'operational',
          status: 1,
        })
      ).toMatchObject({
        health: 'unknown',
        uptime: null,
      })
    }
    expect(
      card({
        monitorMode: 'traffic',
        health: 'operational',
        trafficDataStatus: 'available',
        uptime: 0,
      })
    ).toMatchObject({
      health: 'unknown',
      uptime: 0,
    })
  })

  it('sorts measured metrics numerically with unknowns last in both directions', () => {
    const measured = {
      monitorMode: 'traffic',
      trafficDataStatus: 'available',
    } as const
    const cards = [
      card({ ...measured, avgPingMs: 5000, uptime: 0.97 }),
      card({}, 1),
      card({ ...measured, avgPingMs: 500, uptime: 0 }, 2),
    ]
    for (const metric of ['uptime', 'avgPingMs'] as const) {
      expect(
        sortChannelCards(cards, metric, 'asc').map((c) => c.index)
      ).toEqual([2, 0, 1])
      expect(
        sortChannelCards(cards, metric, 'desc').map((c) => c.index)
      ).toEqual([0, 2, 1])
    }
  })

  it('sorts missing multipliers last and treats zero as a valid price', () => {
    const cards = [
      card({ groupRatio: 1.2 }),
      card({ groupRatio: 0 }, 1),
      card({}, 2),
    ]
    expect(sortChannelCards(cards, 'ratio', 'asc').map((c) => c.index)).toEqual(
      [1, 0, 2]
    )
    expect(
      sortChannelCards(cards, 'ratio', 'desc').map((c) => c.index)
    ).toEqual([0, 1, 2])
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
    expect(computeAggregateHealth([cards[0], cards[5]])).toBe('operational')
    expect(computeAggregateHealth([cards[2], cards[5]])).toBe('partial')
    expect(computeAggregateHealth([cards[2], cards[6]])).toBe('disrupted')
  })

  it('excludes unavailable groups and has no summary without readings', () => {
    const healthy = card({
      monitorMode: 'official',
      officialStatus: 'operational',
    })
    const missing = card({ monitorMode: 'traffic', health: 'operational' })
    expect(computeAggregateHealth([])).toBeNull()
    expect(computeAggregateHealth([missing])).toBeNull()
    expect(computeAggregateHealth([missing, healthy])).toBe('operational')
    expect(
      computeAggregateHealth([
        missing,
        card({ monitorMode: 'official', officialStatus: 'major_outage' }),
      ])
    ).toBe('disrupted')
  })

  it('uses the traffic verdict, including confirmed failures below the sample minimum', () => {
    const quiet = {
      monitorMode: 'traffic',
      officialStatus: 'operational',
      trafficDataStatus: 'insufficient_samples',
      uptime: 1,
    } as const
    const missing = card({ ...quiet, trafficStatus: 'operational' })
    const failing = card({ ...quiet, trafficStatus: 'degraded' }, 1)
    const healthy = card(
      {
        ...quiet,
        trafficDataStatus: 'available',
        trafficStatus: 'operational',
      },
      2
    )
    expect(missing).toMatchObject({ health: 'unknown', uptime: null })
    expect(failing).toMatchObject({ health: 'degraded', uptime: null })
    expect(healthy.health).toBe('operational')
    const cards = [missing, failing, healthy]
    expect(computeAggregateHealth(cards)).toBe('partial')
    expect(
      sortChannelCards(cards, 'status', 'asc').map((c) => c.index)
    ).toEqual([2, 1, 0])
  })
})
