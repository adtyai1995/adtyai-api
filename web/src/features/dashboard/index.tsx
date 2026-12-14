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
import { getRouteApi, useNavigate } from '@tanstack/react-router'
import { Eye, EyeOff } from 'lucide-react'
import {
  useState,
  useCallback,
  useEffect,
  useMemo,
  lazy,
  Suspense,
} from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { FadeIn } from '@/components/page-transition'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useStatus } from '@/hooks/use-status'
import { canViewAllLogs } from '@/lib/adty-permissions'
import { useChartPalette } from '@/lib/chart-theme'
import { useThemeColor } from '@/lib/theme-color'
import { useThemeRadiusPx } from '@/lib/theme-radius'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { ModelsChartPreferences } from './components/models/models-chart-preferences'
import { ModelsFilter } from './components/models/models-filter-dialog'
import { OverviewDashboard } from './components/overview/overview-dashboard'
import { DEFAULT_TIME_GRANULARITY } from './constants'
import { useDashboardHour } from './hooks/use-dashboard-hour'
import {
  buildDefaultDashboardFilters,
  getDefaultDays,
  getSavedChartPreferences,
  getSavedGranularity,
  processChartData,
  saveChartPreferences,
} from './lib'
import {
  getDashboardMaxRangeDays,
  limitDashboardFilters,
  limitDashboardPreferences,
} from './lib/filters'
import {
  type DashboardSectionId,
  DASHBOARD_DEFAULT_SECTION,
  DASHBOARD_SECTION_IDS,
  isAdminOnlyDashboardSection,
} from './section-registry'
import type {
  DashboardChartPreferences,
  DashboardFilters,
  QuotaDataItem,
  UserChartsFilters,
} from './types'

const route = getRouteApi('/_authenticated/dashboard/$section')

const LOG_STAT_CARD_FALLBACK_KEYS = [
  'count',
  'quota',
  'tokens',
  'cache-read',
  'cache-creation',
  'average-rpm',
  'average-tpm',
] as const

const LazyLogStatCards = lazy(() =>
  import('./components/models/log-stat-cards').then((m) => ({
    default: m.LogStatCards,
  }))
)

const LazyModelCharts = lazy(() =>
  import('./components/models/model-charts').then((m) => ({
    default: m.ModelCharts,
  }))
)

const LazyConsumptionDistributionChart = lazy(() =>
  import('./components/models/consumption-distribution-chart').then((m) => ({
    default: m.ConsumptionDistributionChart,
  }))
)

const LazyUserCharts = lazy(() =>
  import('./components/users/user-charts').then((m) => ({
    default: m.UserCharts,
  }))
)

const LazyFlowCharts = lazy(() =>
  import('./components/flow/flow-charts').then((m) => ({
    default: m.FlowCharts,
  }))
)

function LogStatCardsFallback() {
  return (
    <div className='overflow-hidden rounded-[14px] border'>
      <div className='divide-border/60 grid min-w-0 grid-cols-2 divide-x sm:grid-cols-3 lg:grid-cols-7'>
        {LOG_STAT_CARD_FALLBACK_KEYS.map((key, index) => (
          <div
            key={key}
            className={cn(
              'min-w-0 px-2.5 py-1.5 sm:px-3 sm:py-4 xl:px-4',
              index === LOG_STAT_CARD_FALLBACK_KEYS.length - 1 &&
                'col-span-2 sm:col-span-1'
            )}
          >
            <div className='flex items-center gap-1.5 sm:gap-2'>
              <Skeleton className='size-4 rounded-sm sm:size-7 sm:rounded-md' />
              <Skeleton className='h-4 w-16' />
            </div>
            <Skeleton className='mt-1 h-5 w-16 sm:mt-2 sm:h-7 sm:w-20' />
            <Skeleton className='mt-1 hidden h-3.5 w-28 md:block' />
          </div>
        ))}
      </div>
      <div className='border-t px-3 py-2'>
        <Skeleton className='h-4 w-full max-w-md' />
      </div>
    </div>
  )
}

function ModelChartsFallback() {
  return (
    <div className='overflow-hidden rounded-[14px] border'>
      <div className='flex items-center justify-between border-b px-4 py-3 sm:px-5'>
        <Skeleton className='h-5 w-32' />
        <Skeleton className='h-8 w-72' />
      </div>
      <div className='h-96 p-2'>
        <Skeleton className='h-full w-full' />
      </div>
    </div>
  )
}

const SECTION_META: Record<
  DashboardSectionId,
  { titleKey: string; descriptionKey: string }
> = {
  overview: {
    titleKey: 'Overview',
    descriptionKey: 'Monitor balance, usage, and request volume',
  },
  models: {
    titleKey: 'Model Call Analytics',
    descriptionKey: 'Aggregated usage metrics and trend charts.',
  },
  flow: {
    titleKey: 'Flow',
    descriptionKey: 'Filter the traffic flow view by time range and user.',
  },
  users: {
    titleKey: 'User Analytics',
    descriptionKey: 'View user lists, details and balance history.',
  },
}

export function Dashboard() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const params = route.useParams()
  const authUser = useAuthStore((state) => state.auth.user)
  const isAdmin = canViewAllLogs(authUser)
  const { status, loading: statusLoading } = useStatus()
  const maxRangeDays = getDashboardMaxRangeDays(
    status?.log_max_range_days,
    isAdmin
  )
  const rangeReady = isAdmin || Boolean(status) || !statusLoading
  const activeSection = (params.section ??
    DASHBOARD_DEFAULT_SECTION) as DashboardSectionId

  const [modelData, setModelData] = useState<QuotaDataItem[]>([])
  const [dataLoading, setDataLoading] = useState(false)
  const [chartPreferences, setChartPreferences] =
    useState<DashboardChartPreferences>(() => getSavedChartPreferences())
  const now = useDashboardHour()
  const [appliedModelFilters, setAppliedModelFilters] =
    useState<DashboardFilters | null>(null)
  const [userChartsFilters, setUserChartsFilters] = useState<UserChartsFilters>(
    () => {
      const granularity = getSavedGranularity()
      return {
        timeGranularity: granularity,
        selectedRange: getDefaultDays(granularity),
        topUserLimit: 10,
      }
    }
  )
  const [flowSensitiveVisible, setFlowSensitiveVisible] = useState(true)
  const effectiveChartPreferences = useMemo(
    () => limitDashboardPreferences(chartPreferences, maxRangeDays),
    [chartPreferences, maxRangeDays]
  )
  const boundedAppliedFilters = useMemo(
    () =>
      appliedModelFilters &&
      limitDashboardFilters(appliedModelFilters, maxRangeDays),
    [appliedModelFilters, maxRangeDays]
  )
  const effectiveModelFilters = useMemo(
    () =>
      boundedAppliedFilters ??
      buildDefaultDashboardFilters(
        effectiveChartPreferences,
        maxRangeDays,
        new Date(now)
      ),
    [boundedAppliedFilters, effectiveChartPreferences, maxRangeDays, now]
  )
  const currency = useSystemConfigStore((state) => state.config.currency)
  const palette = useChartPalette()
  const hoverStroke = useThemeColor('--foreground')
  const chartRadius = useThemeRadiusPx('--radius-md')
  const activeTimeGranularity =
    effectiveModelFilters.time_granularity || DEFAULT_TIME_GRANULARITY
  const processedModelChartData = useMemo(() => {
    void currency
    return processChartData(
      dataLoading ? [] : modelData,
      activeTimeGranularity,
      t,
      chartRadius,
      palette,
      hoverStroke
    )
  }, [
    modelData,
    dataLoading,
    activeTimeGranularity,
    t,
    chartRadius,
    palette,
    hoverStroke,
    currency,
  ])

  const handleFilterChange = useCallback(
    (filters: DashboardFilters) => {
      setAppliedModelFilters(limitDashboardFilters(filters, maxRangeDays))
    },
    [maxRangeDays]
  )

  const handleResetFilters = useCallback(() => {
    setAppliedModelFilters(null)
  }, [])

  const handleDataUpdate = useCallback(
    (data: QuotaDataItem[], loading: boolean) => {
      setModelData(data)
      setDataLoading(loading)
    },
    []
  )

  const handleChartPreferencesChange = useCallback(
    (preferences: DashboardChartPreferences) => {
      const bounded = limitDashboardPreferences(preferences, maxRangeDays)
      setChartPreferences(bounded)
      setAppliedModelFilters(null)
      saveChartPreferences(bounded)
    },
    [maxRangeDays]
  )

  const meta = SECTION_META[activeSection] ?? SECTION_META.overview
  // adty: the users section shows site-wide data, so it needs the log permission
  const visibleSections = useMemo(
    () =>
      DASHBOARD_SECTION_IDS.filter(
        (section) =>
          section !== 'overview' &&
          (!isAdminOnlyDashboardSection(section) || isAdmin)
      ),
    [isAdmin]
  )
  const sectionDenied = !isAdmin && isAdminOnlyDashboardSection(activeSection)
  useEffect(() => {
    if (sectionDenied) {
      void navigate({
        to: '/dashboard/$section',
        params: { section: DASHBOARD_DEFAULT_SECTION },
        replace: true,
      })
    }
  }, [sectionDenied, navigate])
  const handleSectionChange = useCallback(
    (section: string) => {
      void navigate({
        to: '/dashboard/$section',
        params: { section: section as DashboardSectionId },
      })
    },
    [navigate]
  )
  const showSectionTabs =
    activeSection !== 'overview' && visibleSections.length > 1
  const modelActions =
    activeSection === 'models' ? (
      <>
        <ModelsChartPreferences
          preferences={effectiveChartPreferences}
          maxRangeDays={maxRangeDays}
          onPreferencesChange={handleChartPreferencesChange}
        />
        <ModelsFilter
          preferences={effectiveChartPreferences}
          currentFilters={effectiveModelFilters}
          maxRangeDays={maxRangeDays}
          onFilterChange={handleFilterChange}
          onReset={handleResetFilters}
        />
      </>
    ) : null
  const flowActions =
    activeSection === 'flow' ? (
      <>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon'
                onClick={() => setFlowSensitiveVisible((prev) => !prev)}
                aria-label={
                  flowSensitiveVisible
                    ? t('Hide sensitive data')
                    : t('Show sensitive data')
                }
                className='text-muted-foreground hover:text-foreground size-8'
              />
            }
          >
            {flowSensitiveVisible ? <Eye /> : <EyeOff />}
          </TooltipTrigger>
          <TooltipContent>
            {flowSensitiveVisible
              ? t('Hide sensitive data')
              : t('Show sensitive data')}
          </TooltipContent>
        </Tooltip>
        <ModelsFilter
          preferences={effectiveChartPreferences}
          currentFilters={effectiveModelFilters}
          maxRangeDays={maxRangeDays}
          onFilterChange={handleFilterChange}
          onReset={handleResetFilters}
          titleKey='Flow Filters'
          descriptionKey='Filter the traffic flow view by time range and user.'
        />
      </>
    ) : null
  const sectionActions = modelActions ?? flowActions

  if (activeSection === 'overview' || sectionDenied) {
    return <OverviewDashboard />
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t(meta.titleKey)}</SectionPageLayout.Title>
      <SectionPageLayout.Description>
        {t(meta.descriptionKey)}
      </SectionPageLayout.Description>
      {sectionActions != null && (
        <SectionPageLayout.Actions>
          <div className='flex flex-wrap items-center justify-end gap-2'>
            {sectionActions}
          </div>
        </SectionPageLayout.Actions>
      )}
      <SectionPageLayout.Content>
        <div className='flex flex-col gap-4'>
          {showSectionTabs && (
            <Tabs value={activeSection} onValueChange={handleSectionChange}>
              <TabsList className='max-w-full flex-wrap justify-start group-data-horizontal/tabs:h-auto'>
                {visibleSections.map((section) => (
                  <TabsTrigger key={section} value={section}>
                    {t(SECTION_META[section].titleKey)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
          )}
          {activeSection === 'models' && (
            <>
              <FadeIn>
                <Suspense fallback={<LogStatCardsFallback />}>
                  {rangeReady ? (
                    <LazyLogStatCards
                      filters={effectiveModelFilters}
                      onDataUpdate={handleDataUpdate}
                    />
                  ) : (
                    <LogStatCardsFallback />
                  )}
                </Suspense>
              </FadeIn>
              <FadeIn delay={0.1}>
                <Suspense fallback={<ModelChartsFallback />}>
                  <LazyConsumptionDistributionChart
                    data={modelData}
                    chartData={processedModelChartData}
                    loading={dataLoading}
                    defaultChartType={
                      chartPreferences.consumptionDistributionChart
                    }
                    timeGranularity={activeTimeGranularity}
                  />
                </Suspense>
              </FadeIn>
              <FadeIn delay={0.15}>
                <Suspense fallback={<ModelChartsFallback />}>
                  <LazyModelCharts
                    data={modelData}
                    chartData={processedModelChartData}
                    loading={dataLoading}
                    defaultChartTab={chartPreferences.modelAnalyticsChart}
                    timeGranularity={activeTimeGranularity}
                  />
                </Suspense>
              </FadeIn>
            </>
          )}
          {activeSection === 'users' && (
            <FadeIn>
              <Suspense fallback={<ModelChartsFallback />}>
                <LazyUserCharts
                  filters={userChartsFilters}
                  onFiltersChange={setUserChartsFilters}
                />
              </Suspense>
            </FadeIn>
          )}
          {activeSection === 'flow' && (
            <FadeIn>
              <Suspense fallback={<ModelChartsFallback />}>
                {rangeReady ? (
                  <LazyFlowCharts
                    filters={effectiveModelFilters}
                    sensitiveVisible={flowSensitiveVisible}
                  />
                ) : (
                  <ModelChartsFallback />
                )}
              </Suspense>
            </FadeIn>
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
