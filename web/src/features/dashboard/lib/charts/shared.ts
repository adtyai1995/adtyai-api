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
import type { QuotaDataItem } from '@/features/dashboard/types'
import { chartPaletteRange } from '@/lib/chart-theme'
import { getCurrencyDisplay } from '@/lib/currency'
import { formatInteger } from '@/lib/format'
import { resolveThemeColor } from '@/lib/theme-color'

export type ChartTFunction = (key: string) => string

type TooltipLineItem = {
  key: string
  value: string | number
  datum?: Record<string, unknown>
  hasShape?: boolean
  shapeType?: string
  shapeFill?: string
  shapeStroke?: string
  shapeSize?: number
}

const DEFAULT_HOVER_STROKE = '#0f172a'
const MAX_TOOLTIP_MODELS = 15

export function getDashboardChartColors(domainLength: number): string[] {
  return chartPaletteRange(domainLength)
}

export function resolveChartHoverStroke(strokeColor?: string): string {
  return strokeColor ?? resolveThemeColor('--foreground') ?? DEFAULT_HOVER_STROKE
}

export function renderQuotaCompat(rawQuota: number, digits = 4): string {
  const { config, meta } = getCurrencyDisplay()
  if (meta.kind === 'tokens') return formatInteger(rawQuota)
  const usd = rawQuota / config.quotaPerUnit
  const rate = 'exchangeRate' in meta ? meta.exchangeRate : 1
  const symbol = 'symbol' in meta ? meta.symbol : '$'
  const value = usd * rate
  const fixed = value.toFixed(digits)
  if (Number.parseFloat(fixed) === 0 && rawQuota > 0 && value > 0) {
    return symbol + Math.pow(10, -digits).toFixed(digits)
  }
  return symbol + fixed
}

export function findMaxCreatedAt(data: readonly QuotaDataItem[]): number {
  let maxVal = 0
  for (let i = 0; i < data.length; i += 1) {
    const ts = Number(data[i].created_at) || 0
    if (ts > maxVal) {
      maxVal = ts
    }
  }
  return maxVal
}

export function makeTooltipDimensionUpdateContent(params: {
  tt: ChartTFunction
  otherLabel: string
  otherTooltipColor: string
  formatQuotaValue: (value: number) => string
  collapseOverflow?: boolean
}) {
  const {
    tt,
    otherLabel,
    otherTooltipColor,
    formatQuotaValue,
    collapseOverflow = true,
  } = params
  const isOtherTooltipKey = (key: string) =>
    key === 'Other' || key === otherLabel

  return (array: TooltipLineItem[]) => {
    const modelItems = array.filter((item) => !isOtherTooltipKey(item.key))
    const otherItems = array.filter((item) => isOtherTooltipKey(item.key))
    modelItems.sort((a, b) => (Number(b.value) || 0) - (Number(a.value) || 0))
    let next = [...modelItems, ...otherItems]

    let sum = 0
    for (let i = 0; i < next.length; i += 1) {
      const v = Number(next[i].value) || 0
      const datumTimeSum = next[i].datum?.TimeSum
      if (datumTimeSum) {
        sum = Number(datumTimeSum) || sum
      }
      next[i].value = formatQuotaValue(v)
    }

    if (collapseOverflow && next.length > MAX_TOOLTIP_MODELS) {
      const visible = modelItems.slice(0, MAX_TOOLTIP_MODELS)
      const otherSum = [
        ...modelItems.slice(MAX_TOOLTIP_MODELS),
        ...otherItems,
      ].reduce((acc, item) => {
        const raw = item.datum ? Number(item.datum.rawQuota) || 0 : 0
        return acc + raw
      }, 0)
      next = [
        ...visible,
        {
          key: otherLabel,
          value: formatQuotaValue(otherSum),
          hasShape: true,
          shapeType: 'square',
          shapeFill: otherTooltipColor,
          shapeStroke: otherTooltipColor,
          shapeSize: 8,
        },
      ]
    }

    next.unshift({
      key: tt('Total:'),
      value: formatQuotaValue(sum),
    })
    return next
  }
}
