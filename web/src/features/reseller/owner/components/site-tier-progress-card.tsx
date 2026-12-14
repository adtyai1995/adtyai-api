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
import { ArrowUpRight, CheckCircle2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Progress } from '@/components/ui/progress'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatUsd,
  formatUsdUnits,
  isZeroAmount,
  parseUsdUnits,
  parseUsdUnitsOrZero,
} from '@/lib/money-bigint'

import { getOwnerSiteTierProgress, siteOwnerKeys } from '../api'
import type { OwnerSiteTierItem } from '../types'

const referralRateSourceLabels = {
  site_override: 'Site override',
  tier: 'Site level',
  global_default: 'Global default',
} as const

function formatTrimmedDecimal(raw: string | undefined): string {
  if (!raw) return '—'
  const units = parseUsdUnits(raw, { overflow: 'truncate' })
  if (units === null) return raw
  const absUnits = units < 0n ? -units : units
  const roundedAbs = ((absUnits + 50n) / 100n) * 100n
  return formatUsdUnits(units < 0n ? -roundedAbs : roundedAbs)
}

function computeProgressPercent(currentRaw: string, targetRaw: string): number {
  const target = parseUsdUnitsOrZero(targetRaw)
  if (target <= 0n) return 100
  const current = parseUsdUnitsOrZero(currentRaw)
  if (current <= 0n) return 0
  if (current >= target) return 100
  const basisPoints = Number((current * 10000n) / target)
  return Math.min(100, Math.max(0, basisPoints / 100))
}

function TierRowStatusBadge(props: { item: OwnerSiteTierItem }) {
  const { t } = useTranslation()
  if (props.item.is_current) {
    return <Badge variant='default'>{t('Current level')}</Badge>
  }
  if (props.item.qualified) {
    return (
      <Badge
        variant='outline'
        className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
      >
        {t('Qualified')}
      </Badge>
    )
  }
  return <Badge variant='secondary'>{t('Not yet met')}</Badge>
}

/** Site owner level summary, dual-condition upgrade progress, and full tier ladder. */
export function SiteTierProgressCard(props: { closing?: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const isClosing = Boolean(props.closing)

  const query = useAuthQuery({
    queryKey: siteOwnerKeys.list('tier-progress', {}),
    queryFn: getOwnerSiteTierProgress,
  })

  if (query.isError) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }
  if (query.isPending) {
    return <LoadingState />
  }

  const progress = query.data
  const isManual = progress.tier_mode === 'manual'
  const effectiveSource = progress.effective_referrer_rate_source
  const nextTier = progress.next_tier
  const tiers = progress.tiers ?? []

  const money = (raw: string | undefined) => {
    if (raw == null || raw === '') return '—'
    const num = Number(raw)
    return Number.isFinite(num) ? formatUsd(num, locale) : raw
  }

  const principalRemainingUnits = nextTier
    ? parseUsdUnitsOrZero(nextTier.principal_remaining_usd)
    : 0n
  const depositRemainingUnits = nextTier
    ? parseUsdUnitsOrZero(nextTier.deposit_remaining_usd)
    : 0n
  const principalMet = principalRemainingUnits <= 0n
  const depositMet = depositRemainingUnits <= 0n

  const principalPercent = nextTier
    ? computeProgressPercent(
        progress.effective_principal_usd,
        nextTier.min_principal_usd
      )
    : 100
  const depositPercent = nextTier
    ? computeProgressPercent(progress.margin_balance_usd, nextTier.deposit_usd)
    : 100

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Site level & upgrade progress')}</CardTitle>
        <CardDescription>
          {isManual
            ? t(
                'Your site level is currently pinned by the platform. Dual-condition progress is shown for reference.'
              )
            : t(
                'Automatic site upgrades require meeting both cumulative net customer top-up principal and margin wallet balance thresholds.'
              )}
        </CardDescription>
        <CardAction>
          <Badge variant={isManual ? 'secondary' : 'outline'}>
            {isManual ? t('Pinned by platform') : t('Automatic upgrade')}
          </Badge>
        </CardAction>
      </CardHeader>
      <CardContent className='flex flex-col gap-5'>
        {isClosing && (
          <Alert>
            <AlertDescription>
              {isManual
                ? t(
                    'Your site level remains pinned during the notice period. You can still add margin.'
                  )
                : t(
                    'Automatic site level upgrades and downgrades continue during the notice period. You can still add margin.'
                  )}
            </AlertDescription>
          </Alert>
        )}

        <dl className='grid grid-cols-2 gap-3 sm:grid-cols-4'>
          <div className='bg-muted/35 flex flex-col gap-1 rounded-lg border px-3.5 py-2.5'>
            <dt className='text-muted-foreground text-xs'>
              {t('Current level')}
            </dt>
            <dd className='text-base font-semibold'>
              {progress.tier_name || progress.tier_code || t('Unassigned')}
            </dd>
          </div>
          <div className='bg-muted/35 flex flex-col gap-1 rounded-lg border px-3.5 py-2.5'>
            <dt className='text-muted-foreground text-xs'>
              {t('Current supply discount')}
            </dt>
            <dd className='text-base font-semibold tabular-nums'>
              {formatTrimmedDecimal(progress.cost_factor)}
            </dd>
          </div>
          <div className='bg-muted/35 flex flex-col gap-1 rounded-lg border px-3.5 py-2.5'>
            <dt className='text-muted-foreground text-xs'>
              {t('Current margin balance')}
            </dt>
            <dd className='text-base font-semibold tabular-nums'>
              {money(progress.margin_balance_usd)}
            </dd>
            {!isZeroAmount(progress.deposit_required_usd) && (
              <span className='text-muted-foreground text-[11px] tabular-nums'>
                {t('Required: {{amount}}', {
                  amount: money(progress.deposit_required_usd),
                })}
              </span>
            )}
          </div>
          <div className='bg-muted/35 flex flex-col gap-1 rounded-lg border px-3.5 py-2.5'>
            <dt className='text-muted-foreground text-xs'>
              {t('Current level referral rate')}
            </dt>
            <dd className='text-base font-semibold tabular-nums'>
              {formatTrimmedDecimal(progress.partner_referral_rate)}%
            </dd>
          </div>
          {progress.effective_referrer_rate && (
            <div className='bg-muted/35 flex flex-col gap-1 rounded-lg border px-3.5 py-2.5'>
              <dt className='text-muted-foreground text-xs'>
                {t('Existing referral rate')}
              </dt>
              <dd className='flex flex-wrap items-center gap-1.5 text-base font-semibold tabular-nums'>
                {formatTrimmedDecimal(progress.effective_referrer_rate)}%
                {effectiveSource && (
                  <Badge variant='secondary'>
                    {t(referralRateSourceLabels[effectiveSource])}
                  </Badge>
                )}
              </dd>
            </div>
          )}
        </dl>

        {nextTier && (
          <div className='flex flex-col gap-3 rounded-lg border p-4'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <div className='flex flex-wrap items-center gap-2'>
                <h3 className='text-sm font-semibold'>
                  {t('Next level: {{name}}', { name: nextTier.name })}
                </h3>
                <Badge variant='secondary' className='tabular-nums'>
                  {t('Supply discount {{factor}}', {
                    factor: formatTrimmedDecimal(nextTier.cost_factor),
                  })}
                </Badge>
              </div>
              <span className='text-muted-foreground text-xs'>
                {t('Both conditions must be met')}
              </span>
            </div>

            <div className='grid gap-4 md:grid-cols-2'>
              <div className='bg-muted/25 flex flex-col gap-2.5 rounded-lg border p-3.5'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <span className='text-xs font-medium'>
                    {t('Cumulative customer net top-up principal')}
                  </span>
                  {principalMet ? (
                    <Badge
                      variant='outline'
                      className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                    >
                      {t('Met')}
                    </Badge>
                  ) : (
                    <Badge variant='warning' className='tabular-nums'>
                      {t('{{amount}} remaining', {
                        amount: money(nextTier.principal_remaining_usd),
                      })}
                    </Badge>
                  )}
                </div>
                <Progress
                  value={principalPercent}
                  aria-label={t('Cumulative customer net top-up principal')}
                />
                <div className='text-muted-foreground flex items-center justify-between text-xs tabular-nums'>
                  <span>
                    {money(progress.effective_principal_usd)} /{' '}
                    {money(nextTier.min_principal_usd)}
                  </span>
                  <span>{Math.round(principalPercent)}%</span>
                </div>
              </div>

              <div className='bg-muted/25 flex flex-col gap-2.5 rounded-lg border p-3.5'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <span className='text-xs font-medium'>
                    {t('Margin wallet balance')}
                  </span>
                  {depositMet ? (
                    <Badge
                      variant='outline'
                      className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                    >
                      {t('Met')}
                    </Badge>
                  ) : (
                    <Badge variant='warning' className='tabular-nums'>
                      {t('{{amount}} remaining', {
                        amount: money(nextTier.deposit_remaining_usd),
                      })}
                    </Badge>
                  )}
                </div>
                <Progress
                  value={depositPercent}
                  aria-label={t('Margin wallet balance')}
                />
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {money(progress.margin_balance_usd)} /{' '}
                    {money(nextTier.deposit_usd)}
                  </span>
                  {!depositMet ? (
                    <Button
                      size='sm'
                      variant='outline'
                      className='h-7 gap-1 px-2.5 text-xs'
                      render={
                        <Link
                          to='/site-owner/$section'
                          params={{ section: 'wallets' }}
                        />
                      }
                    >
                      {t('Top up margin')}
                      <ArrowUpRight className='size-3.5' aria-hidden='true' />
                    </Button>
                  ) : (
                    <span className='text-muted-foreground text-xs tabular-nums'>
                      {Math.round(depositPercent)}%
                    </span>
                  )}
                </div>
              </div>
            </div>
          </div>
        )}

        {!isManual && !nextTier && tiers.length > 0 && (
          <div className='flex items-center gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3.5 py-2.5 text-sm font-medium text-emerald-700 dark:text-emerald-400'>
            <CheckCircle2 className='size-4 shrink-0' aria-hidden='true' />
            <span>{t('You have reached the highest site level')}</span>
          </div>
        )}

        <div className='flex flex-col gap-2'>
          <h3 className='text-muted-foreground text-xs font-medium'>
            {t('All enabled site levels')}
          </h3>
          <StaticDataTable
            tableClassName='min-w-[700px]'
            tableProps={{ 'aria-label': t('All enabled site levels') }}
            data={tiers}
            getRowKey={(row) => row.code}
            emptyContent={
              <EmptyState className='min-h-20' title={t('No site levels')} />
            }
            columns={[
              {
                id: 'name',
                header: t('Level'),
                cell: (row) => <span className='font-medium'>{row.name}</span>,
              },
              {
                id: 'principal',
                header: t('Net top-up threshold'),
                cell: (row) => {
                  const isStarter =
                    row.is_default ||
                    (isZeroAmount(row.min_principal_usd) &&
                      isZeroAmount(row.deposit_usd))
                  if (isStarter) {
                    return (
                      <Badge variant='secondary'>
                        {t('Default starter tier (instant on open)')}
                      </Badge>
                    )
                  }
                  if (isZeroAmount(row.min_principal_usd)) {
                    return (
                      <span className='text-muted-foreground text-xs'>
                        {t('No principal threshold')}
                      </span>
                    )
                  }
                  return (
                    <span className='tabular-nums'>
                      {money(row.min_principal_usd)}
                    </span>
                  )
                },
              },
              {
                id: 'deposit',
                header: t('Margin requirement'),
                cellClassName: 'tabular-nums',
                cell: (row) => money(row.deposit_usd),
              },
              {
                id: 'cost-factor',
                header: t('Supply discount'),
                cellClassName: 'tabular-nums font-medium',
                cell: (row) => formatTrimmedDecimal(row.cost_factor),
              },
              {
                id: 'referral-rate',
                header: t('Partner referral rate'),
                cellClassName: 'tabular-nums',
                cell: (row) =>
                  `${formatTrimmedDecimal(row.partner_referral_rate)}%`,
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => <TierRowStatusBadge item={row} />,
              },
            ]}
          />
        </div>
      </CardContent>
    </Card>
  )
}
