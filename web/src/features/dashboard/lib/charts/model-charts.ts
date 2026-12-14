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
import { MAX_CHART_TREND_POINTS } from '@/features/dashboard/constants'
import type {
  ProcessedChartData,
  QuotaDataItem,
} from '@/features/dashboard/types'
import { chartPaletteRange, readChartPalette } from '@/lib/chart-theme'
import { getCurrencyDisplay } from '@/lib/currency'
import { formatShanghaiUnix, SHANGHAI_UTC_OFFSET_MINUTES } from '@/lib/dayjs'
import { formatInteger } from '@/lib/format'
import { formatChartTime, type TimeGranularity } from '@/lib/time'
import type { ISpec } from '@/lib/vchart-core'

import {
  makeTooltipDimensionUpdateContent,
  renderQuotaCompat,
  resolveChartHoverStroke,
  type ChartTFunction,
  availableSeriesLabel,
} from './shared'

const MAX_AREA_MODELS = 15
const MAX_TREND_MODELS = 20
const MAX_RANK_MODELS = 20

function buildEmptyChartSpecs(
  tt: ChartTFunction,
  formatQuotaTotal: (value: number) => string,
  formatInt: (value: number) => string
): ProcessedChartData {
  return {
    spec_pie: {
      type: 'pie',
      data: [{ id: 'id0', values: [] }],
      outerRadius: 0.8,
      innerRadius: 0.5,
      padAngle: 0.6,
      valueField: 'value',
      categoryField: 'type',
      title: {
        visible: true,
        text: tt('Call Count Distribution'),
        subtext: tt('No data available'),
      },
      legends: { visible: false },
      label: { visible: false },
      tooltip: {
        mark: {
          content: [],
        },
      },
    } as unknown as ISpec,
    spec_line: {
      type: 'bar',
      data: [{ id: 'barData', values: [] }],
      xField: 'Time',
      yField: 'Usage',
      seriesField: 'Model',
      stack: true,
      legends: { visible: true, selectMode: 'single' },
    } as unknown as ISpec,
    spec_area: {
      type: 'area',
      data: [{ id: 'areaData', values: [] }],
      xField: 'Time',
      yField: 'Usage',
      seriesField: 'Model',
      stack: false,
      legends: { visible: true, selectMode: 'single' },
    } as unknown as ISpec,
    spec_model_line: {
      type: 'area',
      data: [{ id: 'lineData', values: [] }],
      xField: 'Time',
      yField: 'Count',
      seriesField: 'Model',
      stack: false,
      legends: { visible: true, selectMode: 'single' },
      title: {
        visible: true,
        text: tt('Call Trend'),
      },
    } as unknown as ISpec,
    spec_rank_bar: {
      type: 'bar',
      data: [{ id: 'rankData', values: [] }],
      xField: 'Model',
      yField: 'Count',
      seriesField: 'Model',
      legends: { visible: true, selectMode: 'single' },
      title: {
        visible: true,
        text: tt('Call Count Ranking'),
      },
    } as unknown as ISpec,
    totalQuotaDisplay: formatQuotaTotal(0),
    totalCountDisplay: formatInt(0),
  }
}

/**
 * Process and aggregate model usage chart data into VChart specs.
 */
export function processChartData(
  data: QuotaDataItem[],
  timeGranularity: TimeGranularity = 'day',
  t?: ChartTFunction,
  chartCornerRadius?: number,
  palette: readonly string[] = readChartPalette(),
  strokeColor?: string
): ProcessedChartData {
  const tt: ChartTFunction = t ?? ((x) => x)
  const otherLabel = tt('Other')
  const hoverStroke = resolveChartHoverStroke(strokeColor)

  const formatInt = (value: number) => formatInteger(value)
  const formatQuotaValue = (value: number) => renderQuotaCompat(value, 4)
  const formatQuotaTotal = (value: number) => renderQuotaCompat(value, 2)
  const isOtherTooltipKey = (key: string) =>
    key === 'Other' || key === otherLabel

  if (!data || data.length === 0) {
    return buildEmptyChartSpecs(tt, formatQuotaTotal, formatInt)
  }

  const { config } = getCurrencyDisplay()
  const quotaPerUnit = config.quotaPerUnit
  // Weekly labels start at each row's Shanghai day, as before.
  const bucketSeconds = timeGranularity === 'hour' ? 3600 : 86400
  const shanghaiOffsetSeconds = SHANGHAI_UTC_OFFSET_MINUTES * 60

  // Aggregate all metrics by time and model
  const timeModelMap = new Map<
    number,
    Map<string, { quota: number; count: number; tokens: number }>
  >()
  const modelTotalsMap = new Map<
    string,
    { quota: number; count: number; tokens: number }
  >()
  const unnamedModel = availableSeriesLabel(
    tt('Unknown Model'),
    data.map((row) => row.model_name)
  )
  for (const item of data) {
    const timestamp = Number(item.created_at)
    const bucket =
      Math.floor((timestamp + shanghaiOffsetSeconds) / bucketSeconds) *
        bucketSeconds -
      shanghaiOffsetSeconds
    const model = item.model_name || unnamedModel
    const quota = Number(item.quota) || 0
    const count = Number(item.count) || 0
    const tokens = Number(item.token_used) || 0

    let modelMap = timeModelMap.get(bucket)
    if (!modelMap) {
      modelMap = new Map()
      timeModelMap.set(bucket, modelMap)
    }
    const existing = modelMap.get(model) || { quota: 0, count: 0, tokens: 0 }
    modelMap.set(model, {
      quota: existing.quota + quota,
      count: existing.count + count,
      tokens: existing.tokens + tokens,
    })

    const totalExisting = modelTotalsMap.get(model) || {
      quota: 0,
      count: 0,
      tokens: 0,
    }
    modelTotalsMap.set(model, {
      quota: totalExisting.quota + quota,
      count: totalExisting.count + count,
      tokens: totalExisting.tokens + tokens,
    })
  }

  const timeBuckets = new Set(timeModelMap.keys())
  if (timeBuckets.size < MAX_CHART_TREND_POINTS) {
    const lastBucket = Math.max(...timeBuckets)
    const intervalSeconds =
      timeGranularity === 'week' ? 7 * bucketSeconds : bucketSeconds
    for (let index = 1; index < MAX_CHART_TREND_POINTS; index += 1) {
      timeBuckets.add(lastBucket - index * intervalSeconds)
    }
  }

  const sortedBuckets = [...timeBuckets].sort((a, b) => a - b)
  const firstYear = formatShanghaiUnix(sortedBuckets[0], 'YYYY')
  const lastYear = formatShanghaiUnix(
    sortedBuckets.at(-1) ?? sortedBuckets[0],
    'YYYY'
  )
  const chartTimes = sortedBuckets.map((bucket) => {
    const label = formatChartTime(bucket, timeGranularity)
    const time =
      firstYear === lastYear
        ? label
        : `${formatShanghaiUnix(bucket, 'YYYY')}-${label}`
    return { bucket, time }
  })

  const sortedModels = [...modelTotalsMap.keys()].sort()
  const modelColorDomain = [...new Set([...sortedModels, otherLabel])]
  const modelColorRange = chartPaletteRange(modelColorDomain.length, palette)
  const otherColor = modelColorRange[modelColorDomain.indexOf(otherLabel)]
  const otherTooltipColor =
    typeof otherColor === 'string' ? otherColor : '#a3a3a3'
  const modelColor = {
    type: 'ordinal',
    domain: modelColorDomain,
    range: modelColorRange,
  }

  const totalTimes = [...modelTotalsMap.values()].reduce(
    (sum, x) => sum + (Number(x.count) || 0),
    0
  )
  const totalQuotaRaw = [...modelTotalsMap.values()].reduce(
    (sum, x) => sum + (Number(x.quota) || 0),
    0
  )

  const pieValues = [...modelTotalsMap.entries()]
    .map(([model, stats]) => ({
      type: model,
      value: Number(stats.count) || 0,
    }))
    .sort((a, b) => b.value - a.value)

  const lineValues: Array<{
    Time: string
    Model: string
    rawQuota: number
    Usage: number
    TimeSum: number
  }> = []

  for (const { bucket, time } of chartTimes) {
    const modelMap = timeModelMap.get(bucket)
    let timeData = sortedModels.map((model) => {
      const stats = modelMap?.get(model)
      const rawQuota = Number(stats?.quota) || 0
      const usd = rawQuota ? rawQuota / quotaPerUnit : 0
      const usage = usd ? Number(usd.toFixed(4)) : 0
      return {
        Time: time,
        Model: model,
        rawQuota,
        Usage: usage,
        TimeSum: 0,
      }
    })

    const timeSum = timeData.reduce((sum, item) => sum + item.rawQuota, 0)
    timeData.sort((a, b) => b.rawQuota - a.rawQuota)
    timeData = timeData.map((item) => ({ ...item, TimeSum: timeSum }))
    lineValues.push(...timeData)
  }

  const rankedQuotaModels = [...modelTotalsMap.entries()]
    .map(([model, stats]) => ({
      Model: model,
      Quota: Number(stats.quota) || 0,
    }))
    .sort((a, b) => b.Quota - a.Quota)
  const topAreaModels = new Set(
    rankedQuotaModels.slice(0, MAX_AREA_MODELS).map((m) => m.Model)
  )

  const areaValues: typeof lineValues = []
  for (const { bucket, time } of chartTimes) {
    const buckets = new Map<string, { rawQuota: number; usage: number }>()
    const modelMap = timeModelMap.get(bucket)
    let timeSum = 0
    for (const model of sortedModels) {
      const stats = modelMap?.get(model)
      const rawQuota = Number(stats?.quota) || 0
      const usd = rawQuota ? rawQuota / quotaPerUnit : 0
      const usage = usd ? Number(usd.toFixed(4)) : 0
      timeSum += rawQuota
      const key = topAreaModels.has(model) ? model : otherLabel
      const prev = buckets.get(key) || { rawQuota: 0, usage: 0 }
      buckets.set(key, {
        rawQuota: prev.rawQuota + rawQuota,
        usage: Number((prev.usage + usage).toFixed(4)),
      })
    }
    for (const [model, vals] of buckets) {
      areaValues.push({
        Time: time,
        Model: model,
        rawQuota: vals.rawQuota,
        Usage: vals.usage,
        TimeSum: timeSum,
      })
    }
  }

  const rankedTrendModels = [...modelTotalsMap.entries()]
    .map(([model, stats]) => ({
      Model: model,
      Count: Number(stats.count) || 0,
    }))
    .sort((a, b) => b.Count - a.Count)
  const topTrendModels = rankedTrendModels
    .slice(0, MAX_TREND_MODELS)
    .map((item) => item.Model)
  const otherTrendModels = rankedTrendModels
    .slice(MAX_TREND_MODELS)
    .map((item) => item.Model)

  const modelLineValues: Array<{
    Time: string
    Model: string
    Count: number
  }> = []
  for (const { bucket, time } of chartTimes) {
    const modelMap = timeModelMap.get(bucket)
    const timeData = topTrendModels.map((model) => {
      const stats = modelMap?.get(model)
      return {
        Time: time,
        Model: model,
        Count: Number(stats?.count) || 0,
      }
    })
    if (otherTrendModels.length > 0) {
      const otherCount = otherTrendModels.reduce((sum, model) => {
        const stats = modelMap?.get(model)
        return sum + (Number(stats?.count) || 0)
      }, 0)
      timeData.push({
        Time: time,
        Model: otherLabel,
        Count: otherCount,
      })
    }
    modelLineValues.push(...timeData)
  }

  const allRankValues = rankedTrendModels
  let rankValues: typeof allRankValues
  if (allRankValues.length > MAX_RANK_MODELS) {
    const topModels = allRankValues.slice(0, MAX_RANK_MODELS)
    const otherCount = allRankValues
      .slice(MAX_RANK_MODELS)
      .reduce((sum, item) => sum + item.Count, 0)
    rankValues = [...topModels, { Model: otherLabel, Count: otherCount }]
  } else {
    rankValues = allRankValues
  }

  return {
    spec_pie: {
      type: 'pie',
      data: [{ id: 'id0', values: pieValues }],
      outerRadius: 0.8,
      innerRadius: 0.5,
      padAngle: 0.6,
      valueField: 'value',
      categoryField: 'type',
      pie: {
        style:
          chartCornerRadius == null ? {} : { cornerRadius: chartCornerRadius },
        state: {
          hover: { outerRadius: 0.85, stroke: hoverStroke, lineWidth: 1 },
          selected: { outerRadius: 0.85, stroke: hoverStroke, lineWidth: 1 },
        },
      },
      title: {
        visible: true,
        text: tt('Call Count Distribution'),
      },
      legends: { visible: true, orient: 'left' },
      label: { visible: true },
      color: modelColor,
      tooltip: {
        mark: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.type,
              value: (datum: Record<string, unknown>) =>
                formatInt(Number(datum?.value) || 0),
            },
          ],
        },
      },
      background: { fill: 'transparent' },
      animation: true,
    } as unknown as ISpec,
    spec_line: {
      type: 'bar',
      data: [{ id: 'barData', values: lineValues }],
      xField: 'Time',
      yField: 'Usage',
      seriesField: 'Model',
      stack: true,
      legends: { visible: true, selectMode: 'single' },
      color: modelColor,
      bar: {
        state: {
          hover: { stroke: hoverStroke, lineWidth: 1 },
        },
      },
      tooltip: {
        mark: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                formatQuotaValue(Number(datum?.rawQuota) || 0),
            },
          ],
        },
        dimension: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                Number(datum?.rawQuota) || 0,
            },
          ],
          updateContent: makeTooltipDimensionUpdateContent({
            tt,
            otherLabel,
            otherTooltipColor,
            formatQuotaValue,
          }),
        },
      },
      background: { fill: 'transparent' },
      animation: true,
    } as unknown as ISpec,
    spec_area: {
      type: 'area',
      data: [{ id: 'areaData', values: areaValues }],
      xField: 'Time',
      yField: 'Usage',
      seriesField: 'Model',
      stack: false,
      legends: { visible: true, selectMode: 'single' },
      color: modelColor,
      tooltip: {
        mark: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                formatQuotaValue(Number(datum?.rawQuota) || 0),
            },
          ],
        },
        dimension: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                Number(datum?.rawQuota) || 0,
            },
          ],
          updateContent: makeTooltipDimensionUpdateContent({
            tt,
            otherLabel,
            otherTooltipColor,
            formatQuotaValue,
            collapseOverflow: false,
          }),
        },
      },
      area: {
        style: {
          fillOpacity: 0.08,
          curveType: 'monotone',
        },
      },
      line: {
        style: {
          lineWidth: 2,
          curveType: 'monotone',
        },
      },
      point: { visible: false },
      background: { fill: 'transparent' },
      animation: true,
    } as unknown as ISpec,
    spec_model_line: {
      type: 'area',
      data: [{ id: 'lineData', values: modelLineValues }],
      xField: 'Time',
      yField: 'Count',
      seriesField: 'Model',
      stack: false,
      legends: { visible: true, selectMode: 'single' },
      color: modelColor,
      title: {
        visible: true,
        text: tt('Call Trend'),
      },
      tooltip: {
        mark: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                formatInt(Number(datum?.Count) || 0),
            },
          ],
        },
        dimension: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                Number(datum?.Count) || 0,
            },
          ],
          updateContent: (
            array: Array<{
              key: string
              value: string | number
            }>
          ) => {
            const modelItems = array.filter(
              (item) => !isOtherTooltipKey(item.key)
            )
            const otherItems = array.filter((item) =>
              isOtherTooltipKey(item.key)
            )
            modelItems.sort(
              (a, b) => (Number(b.value) || 0) - (Number(a.value) || 0)
            )
            const ordered = [...modelItems, ...otherItems]

            let sum = 0
            for (let i = 0; i < ordered.length; i += 1) {
              const v = Number(ordered[i].value) || 0
              sum += v
              ordered[i].value = formatInt(v)
            }
            ordered.unshift({
              key: tt('Total:'),
              value: formatInt(sum),
            })
            return ordered
          },
        },
      },
      area: {
        style: {
          fillOpacity: 0.08,
          curveType: 'monotone',
        },
      },
      line: {
        style: {
          lineWidth: 2,
          curveType: 'monotone',
        },
      },
      point: { visible: false },
      background: { fill: 'transparent' },
      animation: true,
    } as unknown as ISpec,
    spec_rank_bar: {
      type: 'bar',
      data: [{ id: 'rankData', values: rankValues }],
      xField: 'Model',
      yField: 'Count',
      seriesField: 'Model',
      legends: { visible: true, selectMode: 'single' },
      color: modelColor,
      title: {
        visible: true,
        text: tt('Call Count Ranking'),
      },
      bar: {
        state: {
          hover: { stroke: hoverStroke, lineWidth: 1 },
        },
      },
      tooltip: {
        mark: {
          content: [
            {
              key: (datum: Record<string, unknown>) => datum?.Model,
              value: (datum: Record<string, unknown>) =>
                formatInt(Number(datum?.Count) || 0),
            },
          ],
        },
      },
      background: { fill: 'transparent' },
      animation: true,
    } as unknown as ISpec,
    totalQuotaDisplay: formatQuotaTotal(totalQuotaRaw),
    totalCountDisplay: formatInt(totalTimes),
  }
}
