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
import { PieChart as PieChartIcon } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { IconBadge } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { useThemeCustomization } from '@/context/theme-customization-provider'
import {
  DEFAULT_TIME_GRANULARITY,
  MODEL_ANALYTICS_CHART_OPTIONS,
} from '@/features/dashboard/constants'
import { processChartData } from '@/features/dashboard/lib'
import type {
  ModelAnalyticsChartTab,
  ProcessedChartData,
  QuotaDataItem,
} from '@/features/dashboard/types'
import { useChartPalette } from '@/lib/chart-theme'
import { useThemeColor } from '@/lib/theme-color'
import { useThemeRadiusPx } from '@/lib/theme-radius'
import type { TimeGranularity } from '@/lib/time'
import { useChartTheme } from '@/lib/use-chart-theme'
import { VCHART_OPTION } from '@/lib/vchart-runtime'
import { VChartCore } from '@/lib/vchart-core'
import { useSystemConfigStore } from '@/stores/system-config-store'

type ChartSpecKey = 'spec_model_line' | 'spec_pie' | 'spec_rank_bar'

const CHART_SPEC_KEYS: Record<ModelAnalyticsChartTab, ChartSpecKey> = {
  trend: 'spec_model_line',
  proportion: 'spec_pie',
  top: 'spec_rank_bar',
}

interface ModelChartsProps {
  data: QuotaDataItem[]
  chartData?: ProcessedChartData
  loading?: boolean
  timeGranularity?: TimeGranularity
  defaultChartTab?: ModelAnalyticsChartTab
}

export function ModelCharts(props: ModelChartsProps) {
  const { t } = useTranslation()
  const { resolvedTheme, themeReady } = useChartTheme()
  const { customization } = useThemeCustomization()
  const currency = useSystemConfigStore((state) => state.config.currency)
  const hoverStroke = useThemeColor('--foreground')
  const chartRadius = useThemeRadiusPx(
    '--radius-md',
    `${customization.preset}:${customization.radius}`
  )
  const [activeTab, setActiveTab] = useState<ModelAnalyticsChartTab>(
    props.defaultChartTab ?? 'trend'
  )
  const [activeTheme, setActiveTheme] = useState<'dark' | 'light' | null>(null)
  const timeGranularity = props.timeGranularity ?? DEFAULT_TIME_GRANULARITY

  useEffect(() => {
    if (props.defaultChartTab) setActiveTab(props.defaultChartTab)
  }, [props.defaultChartTab])

  useEffect(() => {
    if (themeReady) {
      setActiveTheme(resolvedTheme === 'dark' ? 'dark' : 'light')
    }
  }, [resolvedTheme, themeReady])

  const palette = useChartPalette()
  const chartData = useMemo(() => {
    if (props.chartData) return props.chartData
    void currency
    return processChartData(
      props.loading ? [] : props.data,
      timeGranularity,
      t,
      chartRadius,
      palette,
      hoverStroke
    )
  }, [
    props.chartData,
    props.data,
    props.loading,
    timeGranularity,
    t,
    chartRadius,
    palette,
    hoverStroke,
    currency,
  ])

  const spec = chartData[CHART_SPEC_KEYS[activeTab]]
  const specType = typeof spec?.type === 'string' ? spec.type : activeTab
  const chartSpec = useMemo(() => {
    if (!spec || !activeTheme) return null
    return {
      ...spec,
      theme: activeTheme,
      background: 'transparent',
    }
  }, [spec, activeTheme])

  const hasData = props.data.length > 0
  let chartBody = chartSpec ? (
    <VChartCore key={specType} spec={chartSpec} option={VCHART_OPTION} />
  ) : null
  if (props.loading || !activeTheme) {
    chartBody = <Skeleton className='h-full w-full' />
  } else if (!hasData) {
    chartBody = (
      <Empty className='h-full border-0 py-10'>
        <EmptyHeader>
          <EmptyMedia>
            <PieChartIcon />
          </EmptyMedia>
          <EmptyTitle className='text-[14px] font-semibold'>
            {t('No data available')}
          </EmptyTitle>
          <EmptyDescription className='text-dim text-[13px]'>
            {t('No model call records found in the selected time range.')}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className='bg-card border-border overflow-hidden rounded-[14px] border'>
      <div className='flex w-full flex-col gap-1.5 border-b px-3 py-2 sm:gap-3 sm:px-5 sm:py-3 lg:flex-row lg:items-center lg:justify-between'>
        <div className='flex items-center gap-2'>
          <IconBadge tone='chart-4' size='sm'>
            <PieChartIcon />
          </IconBadge>
          <div className='text-[15px] font-semibold tracking-tight'>
            {t('Model Call Analytics')}
          </div>
          <span className='text-muted-foreground text-xs'>
            {t('Total:')} {chartData.totalCountDisplay}
          </span>
        </div>

        <div className='bg-canvas inline-flex h-7 w-full overflow-x-auto rounded-[8px] border p-0.5 sm:h-8 sm:w-auto'>
          {MODEL_ANALYTICS_CHART_OPTIONS.map((tab) => (
            <button
              key={tab.value}
              type='button'
              onClick={() => setActiveTab(tab.value)}
              className={`shrink-0 rounded-md px-3 text-xs font-medium transition-colors ${
                activeTab === tab.value
                  ? 'bg-background text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {t(tab.labelKey)}
            </button>
          ))}
        </div>
      </div>

      <div className='h-[300px] p-1.5 sm:h-96 sm:p-2'>{chartBody}</div>
    </div>
  )
}
