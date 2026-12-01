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
import { keepPreviousData } from '@tanstack/react-query'
import { Loader2, Users } from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { IconBadge } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { getUserQuotaDataByUsers } from '@/features/dashboard/api'
import {
  TIME_GRANULARITY_OPTIONS,
  TIME_RANGE_PRESETS,
} from '@/features/dashboard/constants'
import {
  getDefaultDays,
  processUserChartData,
  saveGranularity,
} from '@/features/dashboard/lib'
import type {
  ProcessedUserChartData,
  UserChartsFilters,
} from '@/features/dashboard/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useChartPalette } from '@/lib/chart-theme'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useThemeColor } from '@/lib/theme-color'
import { getRollingDateRange, type TimeGranularity } from '@/lib/time'
import { useChartTheme } from '@/lib/use-chart-theme'
import { VChartCore } from '@/lib/vchart-core'
import { VCHART_OPTION } from '@/lib/vchart-runtime'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

const USER_CHARTS: {
  value: string
  labelKey: string
  specKey: keyof ProcessedUserChartData
}[] = [
  {
    value: 'rank',
    labelKey: 'User Consumption Ranking',
    specKey: 'spec_user_rank',
  },
  {
    value: 'trend',
    labelKey: 'User Consumption Trend',
    specKey: 'spec_user_trend',
  },
]

const TOP_USER_LIMIT_OPTIONS = [5, 10, 20, 50]

interface UserChartsProps {
  filters: UserChartsFilters
  onFiltersChange: (filters: UserChartsFilters) => void
}

export function UserCharts(props: UserChartsProps) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const currency = useSystemConfigStore((state) => state.config.currency)
  const hoverStroke = useThemeColor('--foreground')
  const { resolvedTheme, themeReady } = useChartTheme()
  const [activeTheme, setActiveTheme] = useState<'dark' | 'light' | null>(null)

  const timeGranularity = props.filters.timeGranularity
  const selectedRange = props.filters.selectedRange
  const topUserLimit = props.filters.topUserLimit
  const onFiltersChange = props.onFiltersChange

  const timeRange = useMemo(() => {
    const { start, end } = getRollingDateRange(selectedRange)
    return {
      start_timestamp: Math.floor(start.getTime() / 1000),
      end_timestamp: Math.floor(end.getTime() / 1000),
    }
  }, [selectedRange])

  const handleRangeChange = useCallback(
    (days: number) => {
      onFiltersChange({ ...props.filters, selectedRange: days })
    },
    [onFiltersChange, props.filters]
  )

  const handleGranularityChange = useCallback(
    (g: TimeGranularity) => {
      saveGranularity(g)
      onFiltersChange({
        ...props.filters,
        timeGranularity: g,
        selectedRange: getDefaultDays(g),
      })
    },
    [onFiltersChange, props.filters]
  )

  const handleTopUserLimitChange = useCallback(
    (limit: number) => {
      onFiltersChange({ ...props.filters, topUserLimit: limit })
    },
    [onFiltersChange, props.filters]
  )

  useEffect(() => {
    if (themeReady) {
      setActiveTheme(resolvedTheme === 'dark' ? 'dark' : 'light')
    }
  }, [resolvedTheme, themeReady])

  const {
    data: userData,
    isPending,
    isFetching,
    isError,
    refetch,
  } = useAuthQuery({
    queryKey: ['dashboard', 'user-quota', userId, timeRange],
    enabled: Boolean(userId),
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getUserQuotaDataByUsers(timeRange, signal)),
    select: (res) => (res.success ? res.data : []),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
  })

  const palette = useChartPalette()
  const chartData = useMemo(() => {
    void currency
    return processUserChartData(
      isPending ? [] : (userData ?? []),
      timeGranularity,
      t,
      topUserLimit,
      palette,
      hoverStroke
    )
  }, [
    userData,
    isPending,
    timeGranularity,
    t,
    topUserLimit,
    palette,
    hoverStroke,
    currency,
  ])

  const chartSpecs = useMemo(() => {
    if (!activeTheme) return null
    return {
      spec_user_rank: {
        ...chartData.spec_user_rank,
        theme: activeTheme,
        background: 'transparent',
      },
      spec_user_trend: {
        ...chartData.spec_user_trend,
        theme: activeTheme,
        background: 'transparent',
      },
    }
  }, [chartData, activeTheme])

  const hasData = (userData?.length ?? 0) > 0

  return (
    <div className='space-y-3'>
      <div className='flex items-center gap-1.5 overflow-x-auto pb-1 sm:gap-2'>
        <Tabs
          value={String(selectedRange)}
          onValueChange={(value) => handleRangeChange(Number(value))}
          className='shrink-0'
        >
          <TabsList>
            {TIME_RANGE_PRESETS.map((preset) => (
              <TabsTrigger
                key={preset.days}
                value={String(preset.days)}
                className='px-2.5 text-xs'
              >
                {t(preset.label)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>

        <Tabs
          value={timeGranularity}
          onValueChange={(value) =>
            handleGranularityChange(value as TimeGranularity)
          }
          className='shrink-0'
        >
          <TabsList>
            {TIME_GRANULARITY_OPTIONS.map((opt) => (
              <TabsTrigger
                key={opt.value}
                value={opt.value}
                className='px-2.5 text-xs'
              >
                {t(opt.label)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>

        <Tabs
          value={String(topUserLimit)}
          onValueChange={(value) => handleTopUserLimitChange(Number(value))}
          className='shrink-0'
        >
          <TabsList>
            <span className='text-muted-foreground px-2 text-xs font-medium whitespace-nowrap'>
              {t('Top Users')}
            </span>
            {TOP_USER_LIMIT_OPTIONS.map((limit) => (
              <TabsTrigger
                key={limit}
                value={String(limit)}
                className='px-2.5 text-xs'
              >
                {t('Top {{count}}', { count: limit })}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>

        {isFetching && (
          <Loader2 className='text-muted-foreground size-4 animate-spin' />
        )}
      </div>

      {isError ? (
        <div className='rounded-lg border'>
          <ErrorState onRetry={() => void refetch()} />
        </div>
      ) : (
        <div className='grid gap-3'>
          {USER_CHARTS.map((chart) => {
            const chartSpec = chartSpecs?.[chart.specKey]
            const specType =
              chartSpec &&
              'type' in chartSpec &&
              typeof chartSpec.type === 'string'
                ? chartSpec.type
                : chart.value

            let chartBody = chartSpec ? (
              <VChartCore
                key={specType}
                spec={chartSpec}
                option={VCHART_OPTION}
              />
            ) : null
            if (isPending || !activeTheme) {
              chartBody = <Skeleton className='h-full w-full' />
            } else if (!hasData) {
              chartBody = (
                <Empty className='h-full border-0 py-10'>
                  <EmptyHeader>
                    <EmptyMedia>
                      <Users />
                    </EmptyMedia>
                    <EmptyTitle className='text-[14px] font-semibold'>
                      {t('No data available')}
                    </EmptyTitle>
                    <EmptyDescription className='text-dim text-[13px]'>
                      {t(
                        'No user consumption records found in the selected time range.'
                      )}
                    </EmptyDescription>
                  </EmptyHeader>
                </Empty>
              )
            }

            return (
              <div
                key={chart.value}
                className='overflow-hidden rounded-lg border'
              >
                <div className='flex w-full items-center gap-2 border-b px-3 py-2 sm:px-5 sm:py-3'>
                  <IconBadge tone='info' size='sm'>
                    <Users />
                  </IconBadge>
                  <div className='text-[15px] font-semibold tracking-tight'>
                    {t(chart.labelKey)}
                  </div>
                </div>

                <div className='h-[300px] p-1.5 sm:h-96 sm:p-2'>
                  {chartBody}
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
