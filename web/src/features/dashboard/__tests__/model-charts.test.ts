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

import type { TimeGranularity } from '@/lib/time'

import { processChartData } from '../lib/charts/model-charts'
import { processUserChartData } from '../lib/charts/user-charts'
import type { QuotaDataItem } from '../types'

function usageAt(timestamp: string, count: number): QuotaDataItem {
  return {
    created_at: Date.parse(timestamp) / 1000,
    model_name: 'gpt-4o',
    count,
  }
}

function callTrend(data: QuotaDataItem[], granularity: TimeGranularity) {
  const { spec_model_line: spec } = processChartData(data, granularity)
  const { xField, data: series } = spec as unknown as {
    xField: string
    data: [
      { values: Array<{ Count: number } & Record<string, number | string>> },
    ]
  }
  return series[0].values.map((point) => ({
    time: point[xField],
    count: point.Count,
  }))
}

describe('localized dashboard chart labels', () => {
  const rows = [
    { created_at: 1_800_000_000, count: 3, quota: 13 },
    {
      created_at: 1_800_000_000,
      model_name: 'Unknown',
      username: 'unknown',
      count: 7,
      quota: 17,
    },
  ]
  const translate = (key: string) => `译文-${key}`

  it('keeps a real model named Unknown separate from an unnamed model', () => {
    const { spec_rank_bar } = processChartData(rows, 'day', translate)
    const rank = spec_rank_bar as unknown as {
      data: [{ values: { Model: string; Count: number }[] }]
    }
    expect(rank.data[0].values).toHaveLength(2)
    expect(rank.data[0].values).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ Model: 'Unknown', Count: 7 }),
        expect.objectContaining({
          Model: expect.stringMatching(/^译文-/),
          Count: 3,
        }),
      ])
    )
  })

  it('keeps a real user named unknown separate from an unnamed user', () => {
    const { spec_user_rank } = processUserChartData(rows, 'day', translate)
    const rank = spec_user_rank as unknown as {
      data: [{ values: { User: string; rawQuota: number }[] }]
    }
    expect(rank.data[0].values).toHaveLength(2)
    expect(rank.data[0].values).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ User: 'unknown', rawQuota: 17 }),
        expect.objectContaining({
          User: expect.stringMatching(/^译文-/),
          rawQuota: 13,
        }),
      ])
    )
  })
})

describe('model call trend', () => {
  it.each(['hour', 'day', 'week'] as const)(
    'retains earlier %s points in chronological order when filling a sparse trend',
    (granularity) => {
      const trend = callTrend(
        [
          usageAt('2026-12-09T12:00:00+08:00', 5),
          usageAt('2026-10-01T12:00:00+08:00', 2),
        ],
        granularity
      )

      const counts = trend.map((point) => point.count)
      expect(counts.filter((count) => count !== 0)).toEqual([2, 5])
      expect(counts).toContain(0)
    }
  )

  it('keeps matching month-days in separate years while summing rows within a Shanghai day', () => {
    const trend = callTrend(
      [
        usageAt('2026-12-09T07:00:00+08:00', 21),
        usageAt('2025-12-09T12:00:00+08:00', 11),
        usageAt('2025-12-10T12:00:00+08:00', 2),
        usageAt('2025-12-11T12:00:00+08:00', 3),
        usageAt('2025-12-12T12:00:00+08:00', 4),
        usageAt('2025-12-13T12:00:00+08:00', 5),
        usageAt('2025-12-14T12:00:00+08:00', 6),
        usageAt('2025-12-15T12:00:00+08:00', 7),
        usageAt('2026-12-09T23:00:00+08:00', 3),
      ],
      'day'
    )

    expect(trend.map((point) => point.count)).toEqual([
      11, 2, 3, 4, 5, 6, 7, 24,
    ])
    expect(new Set(trend.map((point) => point.time)).size).toBe(8)
  })
})
