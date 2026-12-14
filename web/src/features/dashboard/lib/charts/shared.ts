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
import { chartPaletteRange } from '@/lib/chart-theme'
import { getCurrencyDisplay } from '@/lib/currency'
import { resolveThemeColor } from '@/lib/theme-color'

export type ChartTFunction = (key: string) => string

// VChart groups by the displayed series name. Reserve a distinct label for
// missing values even if a real series uses the localized fallback name.
export function availableSeriesLabel(
  label: string,
  names: (string | undefined)[]
) {
  const used = new Set(names)
  let candidate = label
  for (let index = 2; used.has(candidate); index++) {
    candidate = `${label} (${index})`
  }
  return candidate
}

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
  return (
    strokeColor ?? resolveThemeColor('--foreground') ?? DEFAULT_HOVER_STROKE
  )
}

export function renderQuotaCompat(rawQuota: number, digits = 4): string {
  const { config, meta } = getCurrencyDisplay()
  const usd = rawQuota / config.quotaPerUnit
  const value = usd * meta.exchangeRate
  const fixed = value.toFixed(digits)
  if (Number.parseFloat(fixed) === 0 && rawQuota > 0 && value > 0) {
    return meta.symbol + Math.pow(10, -digits).toFixed(digits)
  }
  return meta.symbol + fixed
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
