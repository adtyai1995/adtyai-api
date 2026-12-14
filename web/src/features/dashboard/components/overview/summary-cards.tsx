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
import { Link } from '@tanstack/react-router'
import { ArrowRight, Flame, ShieldCheck, TrendingDown } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { StaggerContainer, StaggerItem } from '@/components/page-transition'
import { Button } from '@/components/ui/button'
import { getUserQuotaDates } from '@/features/dashboard/api'
import { useSummaryCardsConfig } from '@/features/dashboard/hooks/use-dashboard-config'
import { useDashboardHour } from '@/features/dashboard/hooks/use-dashboard-hour'
import { getDashboardMaxRangeDays } from '@/features/dashboard/lib/filters'
import type { QuotaDataItem } from '@/features/dashboard/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { getCurrencyLabel, isCurrencyDisplayEnabled } from '@/lib/currency'
import { SHANGHAI_UTC_OFFSET_MINUTES } from '@/lib/dayjs'
import { formatCompactNumber, formatNumber, formatQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { StatCard } from '../ui/stat-card'

const SUMMARY_SPARKLINE_BUCKETS = 12
const DAY_SECONDS = 24 * 60 * 60
// adty: Runway uses the average daily spend over this many days (task 8.7)
const RUNWAY_AVERAGE_DAYS = 7

type SummarySparklineKey = 'monthSpend' | 'todayRequests' | 'todayTokens'

/**
 * The window covers both the month so far and the last 7 days; the cards
 * split it by timestamp. The end gets the same one-hour buffer as
 * computeTimeRange so the current hour bucket is included.
 *
 * "Today" and "this month" are Asia/Shanghai calendar days like every other
 * business date in the product, not the browser's local day. Shanghai has no
 * DST, so a fixed offset is exact.
 */
function getSummaryWindow(nowMs: number) {
  const now = Math.floor(nowMs / 1000)
  const offsetSeconds = SHANGHAI_UTC_OFFSET_MINUTES * 60
  const shanghaiNow = new Date((now + offsetSeconds) * 1000)
  // Read the shifted instant through the UTC getters: they then hold the
  // Shanghai wall-clock fields.
  const todayStartTs =
    Math.floor((now + offsetSeconds) / DAY_SECONDS) * DAY_SECONDS -
    offsetSeconds
  const monthStartTs =
    Date.UTC(shanghaiNow.getUTCFullYear(), shanghaiNow.getUTCMonth(), 1) /
      1000 -
    offsetSeconds
  const weekStartTs = now - RUNWAY_AVERAGE_DAYS * DAY_SECONDS
  return {
    start: Math.min(monthStartTs, weekStartTs),
    end: now + 3600,
    now,
    todayStart: todayStartTs,
    monthStart: monthStartTs,
    weekStart: weekStartTs,
  }
}

type SummaryWindow = ReturnType<typeof getSummaryWindow>

function getBucketIndex(
  timestamp: number,
  start: number,
  end: number,
  bucketCount: number
): number {
  if (end <= start) return 0
  const ratio = (timestamp - start) / (end - start)
  return Math.min(bucketCount - 1, Math.max(0, Math.floor(ratio * bucketCount)))
}

function emptyBuckets(): number[] {
  return Array.from({ length: SUMMARY_SPARKLINE_BUCKETS }, () => 0)
}

function summarizeUsage(data: QuotaDataItem[], window: SummaryWindow) {
  let monthSpend = 0
  let todayRequests = 0
  let todayTokens = 0
  let weekSpend = 0
  const sparklines: Record<SummarySparklineKey, number[]> = {
    monthSpend: emptyBuckets(),
    todayRequests: emptyBuckets(),
    todayTokens: emptyBuckets(),
  }

  for (const item of data) {
    const timestamp = Number(item.created_at) || 0
    const quota = Number(item.quota) || 0
    const count = Number(item.count) || 0
    const tokens = Number(item.token_used) || 0
    if (timestamp >= window.weekStart) weekSpend += quota
    if (timestamp >= window.monthStart) {
      monthSpend += quota
      sparklines.monthSpend[
        getBucketIndex(
          timestamp,
          window.monthStart,
          window.now,
          SUMMARY_SPARKLINE_BUCKETS
        )
      ] += quota
    }
    if (timestamp >= window.todayStart) {
      const index = getBucketIndex(
        timestamp,
        window.todayStart,
        window.now,
        SUMMARY_SPARKLINE_BUCKETS
      )
      todayRequests += count
      todayTokens += tokens
      sparklines.todayRequests[index] += count
      sparklines.todayTokens[index] += tokens
    }
  }

  return {
    monthSpend,
    todayRequests,
    todayTokens,
    dailyAverage: weekSpend / RUNWAY_AVERAGE_DAYS,
    sparklines,
  }
}

function getRunwayDays(remainQuota: number, dailyUsage: number): number | null {
  if (remainQuota <= 0 || dailyUsage <= 0) return null
  const days = remainQuota / dailyUsage
  if (!Number.isFinite(days)) return null
  return days
}

type HealthLevel = 'healthy' | 'caution' | 'critical'

function getHealthLevel(remainQuota: number, dailyUsage: number): HealthLevel {
  if (remainQuota <= 0) return 'critical'
  const days = getRunwayDays(remainQuota, dailyUsage)
  if (days !== null && days < 3) return 'caution'
  return 'healthy'
}

const HEALTH_CONFIG: Record<
  HealthLevel,
  { dotClass: string; labelKey: string }
> = {
  healthy: {
    dotClass: 'bg-success',
    labelKey: 'Healthy',
  },
  caution: {
    dotClass: 'bg-warning',
    labelKey: 'Low balance',
  },
  critical: {
    dotClass: 'bg-destructive',
    labelKey: 'Balance depleted',
  },
}

export function SummaryCards() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const { status, loading } = useStatus()
  const maxRangeDays = getDashboardMaxRangeDays(status?.log_max_range_days)

  const isSiteStaff = (user?.staff_site_id ?? 0) > 0
  const isPureSiteOwner = Boolean(
    user?.adty_site_owner && user.role < ROLE.ADMIN
  )
  const isTeamEmployee = user?.is_team_employee === true
  const hasTeam = user?.adty_has_team === true
  const hidePersonalBalance = isSiteStaff || isPureSiteOwner || isTeamEmployee
  const showTeamQuotaPanel = isTeamEmployee && hasTeam
  const showRightPanel = !hidePersonalBalance || showTeamQuotaPanel

  const now = useDashboardHour()
  const summaryWindow = useMemo(() => getSummaryWindow(now), [now])
  const remainQuota = Number(user?.quota ?? 0)

  const teamMineQuery = useAuthQuery({
    queryKey: ['adty-team', 'mine'],
    enabled: showTeamQuotaPanel && Boolean(user?.id),
    queryFn: async () => {
      const response = await api.get('/api/adty/teams/mine')
      const body = response.data as {
        success?: boolean
        data?: {
          team?: {
            name?: string
            shared_quota?: number
            status?: string
          } | null
        }
      }
      if (!body.success) {
        throw createServerError(body, t('Failed to load data'))
      }
      return body.data?.team ?? null
    },
    staleTime: 60 * 1000,
    meta: { errorToast: false },
  })
  const team = teamMineQuery.data

  const usageTrendQuery = useAuthQuery({
    queryKey: [
      'dashboard',
      'overview',
      'summary-sparklines',
      user?.id,
      summaryWindow.start,
      summaryWindow.end,
      maxRangeDays,
    ],
    enabled: Boolean(user?.id) && (Boolean(status) || !loading),
    queryFn: async ({ signal }) => {
      const data: QuotaDataItem[] = []
      const maxRangeSeconds = maxRangeDays * DAY_SECONDS
      // Fetch serially to bound load when the configured limit is one day.
      // Quota rows use inclusive timestamps, so adjacent segments cannot share
      // a boundary second.
      let start = summaryWindow.start
      while (start <= summaryWindow.end) {
        signal.throwIfAborted()
        const end = Math.min(summaryWindow.end, start + maxRangeSeconds)
        const response = requireServerSuccess(
          await getUserQuotaDates(
            {
              start_timestamp: start,
              end_timestamp: end,
              default_time: 'hour',
            },
            false,
            signal
          )
        )
        data.push(...(response.data ?? []))
        start = end + 1
      }
      return { success: true, data }
    },
    staleTime: 60 * 1000,
  })

  const currencyEnabledFromStore = isCurrencyDisplayEnabled()
  const statusCurrencyFlag =
    typeof status?.display_in_currency === 'boolean'
      ? Boolean(status.display_in_currency)
      : undefined
  const currencyEnabled =
    statusCurrencyFlag !== undefined
      ? statusCurrencyFlag
      : currencyEnabledFromStore
  const currencyLabel = currencyEnabled ? getCurrencyLabel() : 'Tokens'

  const usage = useMemo(
    () => summarizeUsage(usageTrendQuery.data?.data ?? [], summaryWindow),
    [summaryWindow, usageTrendQuery.data?.data]
  )

  const healthLevel = getHealthLevel(remainQuota, usage.dailyAverage)
  const healthCfg = HEALTH_CONFIG[healthLevel]
  const runwayDays = getRunwayDays(remainQuota, usage.dailyAverage)

  let runwayDisplay: string
  if (runwayDays !== null) {
    if (runwayDays < 1) {
      runwayDisplay = t('Less than 1 day left')
    } else if (runwayDays > 999) {
      runwayDisplay = `999+ ${t('days')}`
    } else {
      runwayDisplay = `~${formatNumber(Math.floor(runwayDays), locale)} ${t('days')}`
    }
  } else if (remainQuota <= 0) {
    runwayDisplay = t('Balance depleted')
  } else {
    runwayDisplay = t('No recent usage')
  }

  const statsLoading = loading || usageTrendQuery.isLoading
  const statsError = usageTrendQuery.isError

  const items = useSummaryCardsConfig({
    monthSpendDisplay: statsError ? '—' : formatQuota(usage.monthSpend),
    todayRequestsDisplay: statsError
      ? '—'
      : formatNumber(usage.todayRequests, locale),
    todayTokensDisplay: statsError
      ? '—'
      : formatCompactNumber(usage.todayTokens, locale),
    currencyEnabled,
    currencyLabel,
  }).map((config, index) => {
    const tones = ['accent-1', 'accent-2', 'accent-3'] as const

    return {
      key: config.key,
      title: config.title,
      value: config.value,
      desc: config.description,
      icon: config.icon,
      tone: tones[index] ?? 'accent-3',
      sparkline: statsError ? undefined : usage.sparklines[config.key],
      sparklineVariant: 'line' as const,
    }
  })

  return (
    <div className='bg-card border-border overflow-hidden rounded-[14px] border'>
      <div
        className={cn(
          'grid',
          showRightPanel && 'xl:grid-cols-[minmax(0,1fr)_19rem]'
        )}
      >
        <div className='flex flex-col gap-4 p-4 sm:p-5'>
          <div className='flex flex-wrap items-start justify-between gap-3'>
            <div className='flex flex-col gap-1'>
              <h3 className='text-[15px] font-semibold tracking-tight'>
                {t('Usage at a glance')}
              </h3>
              <p className='text-dim text-[13px]'>
                {t('Monitor balance, usage, and request volume')}
              </p>
            </div>
            {statsError && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => void usageTrendQuery.refetch()}
              >
                {t('Retry')}
              </Button>
            )}
          </div>
          {/* Design system §4: one 14px shell, cells joined by 1px rules. */}
          <StaggerContainer className='bg-border grid min-w-0 grid-cols-3 gap-px overflow-hidden rounded-[12px] border'>
            {items.map((it) => (
              <StaggerItem
                key={it.key}
                className='bg-card min-w-0 px-3 py-3.5 sm:px-4'
              >
                <StatCard
                  title={it.title}
                  value={it.value}
                  description={it.desc}
                  icon={it.icon}
                  tone={it.tone}
                  sparkline={it.sparkline}
                  sparklineVariant={it.sparklineVariant}
                  loading={statsLoading}
                  compactMobile
                />
              </StaggerItem>
            ))}
          </StaggerContainer>
        </div>

        {showTeamQuotaPanel && (
          <div className='flex flex-col justify-between gap-4 border-t p-4 sm:p-5 xl:border-t-0 xl:border-l'>
            <div className='flex flex-col gap-3'>
              <div className='flex items-center justify-between gap-2'>
                <span className='text-faint text-[12px] font-medium'>
                  {t('Shared quota')}
                </span>
                <span className='text-dim truncate text-[11.5px] font-medium'>
                  {team?.name || t('Team employee account')}
                </span>
              </div>

              <div
                className={cn(
                  'font-display text-[28px] leading-none font-extrabold tracking-[-0.02em] tabular-nums',
                  team ? 'text-foreground' : 'text-faint'
                )}
              >
                {team ? formatQuota(Number(team.shared_quota ?? 0)) : '—'}
              </div>

              <div className='border-t pt-3'>
                <div className='text-faint flex items-center gap-1 text-[11.5px] leading-none font-medium'>
                  <Flame className='size-3 shrink-0' aria-hidden='true' />
                  <span className='truncate'>{t('7-day daily average')}</span>
                </div>
                <div className='mt-1.5 truncate text-[13px] font-semibold tabular-nums'>
                  {formatQuota(usage.dailyAverage)}
                </div>
              </div>
            </div>

            <Button
              variant='brand'
              className='justify-between'
              render={<Link to='/my-team' />}
            >
              <span>{t('My team')}</span>
              <ArrowRight data-icon='inline-end' />
            </Button>
          </div>
        )}

        {!hidePersonalBalance && (
          <div className='flex flex-col justify-between gap-4 border-t p-4 sm:p-5 xl:border-t-0 xl:border-l'>
            <div className='flex flex-col gap-3'>
              <div className='flex items-center justify-between gap-2'>
                <span className='text-faint text-[12px] font-medium'>
                  {t('Credit remaining')}
                </span>
                <span className='flex items-center gap-1.5'>
                  <span
                    className={cn('size-1.5 rounded-full', healthCfg.dotClass)}
                    aria-hidden='true'
                  />
                  <span className='text-dim text-[11.5px] font-medium'>
                    {t(healthCfg.labelKey)}
                  </span>
                </span>
              </div>

              <div
                className={cn(
                  'font-display text-[28px] leading-none font-extrabold tracking-[-0.02em] tabular-nums',
                  user ? 'text-foreground' : 'text-faint'
                )}
              >
                {user ? formatQuota(remainQuota) : '—'}
              </div>

              <div className='divide-border grid grid-cols-2 divide-x border-t pt-3'>
                <div className='min-w-0 pr-3'>
                  <div className='text-faint flex items-center gap-1 text-[11.5px] leading-none font-medium'>
                    <Flame className='size-3 shrink-0' aria-hidden='true' />
                    <span className='truncate'>{t('7-day daily average')}</span>
                  </div>
                  <div className='mt-1.5 truncate text-[13px] font-semibold tabular-nums'>
                    {formatQuota(usage.dailyAverage)}
                  </div>
                </div>
                <div className='min-w-0 pl-3'>
                  <div className='text-faint flex items-center gap-1 text-[11.5px] leading-none font-medium'>
                    {runwayDays !== null && runwayDays < 3 ? (
                      <TrendingDown
                        className='size-3 shrink-0'
                        aria-hidden='true'
                      />
                    ) : (
                      <ShieldCheck
                        className='size-3 shrink-0'
                        aria-hidden='true'
                      />
                    )}
                    <span className='truncate'>{t('Runway')}</span>
                  </div>
                  <div
                    className={cn(
                      'mt-1.5 truncate text-[13px] font-semibold tabular-nums',
                      healthLevel === 'critical' && 'text-destructive',
                      healthLevel === 'caution' && 'text-warning'
                    )}
                  >
                    {runwayDisplay}
                  </div>
                </div>
              </div>
            </div>

            <Button
              variant='brand'
              className='justify-between'
              render={<Link to='/wallet' />}
            >
              <span>{t('Wallet')}</span>
              <ArrowRight data-icon='inline-end' />
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}
