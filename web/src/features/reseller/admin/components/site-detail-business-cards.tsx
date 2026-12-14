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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { formatCurrencyFromUSD, formatQuotaWithCurrency } from '@/lib/currency'
import { formatUserIdentity } from '@/lib/format-user-identity'

import { getSiteCustomers, SITE_ADMIN_PAGE_SIZE, siteAdminKeys } from '../api'
import type { SiteStatsResponse } from '../types'

export function SiteBusinessStatsCard(props: {
  data: SiteStatsResponse | undefined
  isPending: boolean
  isError: boolean
  onRetry: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const totals = props.data?.stats.total
  const breakdown = props.data?.breakdown
  const payerLabels: Record<string, string> = {
    team: t('Team'),
    personal: t('Personal'),
  }
  const dimensions = breakdown
    ? [
        { label: t('Model'), rows: breakdown.by_model ?? [] },
        { label: t('Group'), rows: breakdown.by_group ?? [] },
        {
          label: t('Payer'),
          rows: (breakdown.by_payer ?? []).map((row) => ({
            ...row,
            key: payerLabels[row.key] ?? row.key,
          })),
        },
      ]
    : []
  const missing = breakdown
    ? [
        {
          label: t('Unverified payer for this site'),
          ...breakdown.unverified,
        },
        {
          label: t('Unknown site across all consumption logs'),
          ...breakdown.unknown_site,
        },
      ]
    : []

  return (
    <div className='flex flex-col gap-8'>
      <ContentSection
        title={t('Business data')}
        description={
          props.data
            ? `${props.data.stats.from} – ${props.data.stats.to}`
            : undefined
        }
      >
        {props.isError && <ErrorState onRetry={props.onRetry} />}
        {props.isPending && <LoadingState />}
        {props.data && (
          <dl className='border-border bg-border grid grid-cols-2 gap-px overflow-hidden rounded-[14px] border lg:grid-cols-4'>
            {[
              [t('Revenue'), `${totals?.revenue_usd ?? '0'} USD`],
              [t('Earnings'), `${totals?.earning_usd ?? '0'} USD`],
              [t('Top-up'), `${totals?.topup_usd ?? '0'} USD`],
              [
                t('Withdrawn'),
                props.data.withdrawn_usd
                  ? `${props.data.withdrawn_usd} USD`
                  : '-',
              ],
            ].map(([label, value]) => (
              <div
                key={label}
                className='bg-card flex flex-col gap-2 px-5 py-4'
              >
                <dt className='text-dim text-[12px] leading-none'>{label}</dt>
                <dd className='font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
                  {value}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </ContentSection>

      {props.data &&
        dimensions.map(({ label, rows }) => (
          <ContentSection key={label} title={label}>
            <StaticDataTable
              tableProps={{ 'aria-label': label }}
              data={rows}
              getRowKey={(row) => row.key}
              emptyContent={
                <EmptyState className='min-h-16' title={t('No data')} />
              }
              columns={[
                { id: 'key', header: label, cell: (row) => row.key || '—' },
                {
                  id: 'requests',
                  header: t('Requests'),
                  cellClassName: 'tabular-nums',
                  cell: (row) => row.requests,
                },
                {
                  id: 'quota',
                  header: t('Usage (USD)'),
                  cellClassName: 'tabular-nums',
                  cell: (row) =>
                    formatCurrencyFromUSD(Number(row.usd), { locale }),
                },
              ]}
            />
          </ContentSection>
        ))}

      {props.data &&
        missing
          .filter((row) => row.requests > 0)
          .map((row) => (
            <p
              key={row.label}
              className='text-dim max-w-[80ch] text-[13px] leading-relaxed tabular-nums'
            >
              {row.label} · {t('Requests')} {row.requests} · {t('Usage (USD)')}{' '}
              {formatQuotaWithCurrency(row.quota, {
                locale,
                digitsLarge: 6,
                digitsSmall: 6,
              })}
            </p>
          ))}
    </div>
  )
}

export function SiteCustomersCard(props: { siteId: number }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useAuthQuery({
    queryKey: siteAdminKeys.list('customers', { id: props.siteId, page }),
    queryFn: () => getSiteCustomers(props.siteId, page),
  })
  const riskLabel = (flag: string) => {
    if (flag === 'self_use') return t('Possible self-use')
    if (flag === 'migration') return t('Possible main site migration')
    if (flag === 'partner_overlap') return t('Partner overlap')
    return '-'
  }
  return (
    <ContentSection title={t('Customers')}>
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isPending ? (
        <LoadingState />
      ) : (
        <>
          <StaticDataTable
            tableClassName='min-w-[640px]'
            tableProps={{ 'aria-label': t('Customers') }}
            data={query.data?.items ?? []}
            getRowKey={(row) => String(row.id)}
            emptyContent={
              <EmptyState className='min-h-24' title={t('No data')} />
            }
            columns={[
              {
                id: 'user',
                header: t('User'),
                cellClassName: 'tabular-nums',
                cell: (row) => formatUserIdentity(row.id, row.username),
              },
              {
                id: 'email',
                header: t('Email'),
                cell: (row) => row.email || '-',
              },
              {
                id: 'quota',
                header: t('Balance'),
                cellClassName: 'tabular-nums',
                cell: (row) => formatQuotaWithCurrency(row.quota),
              },
              {
                id: 'used',
                header: t('Used'),
                cellClassName: 'tabular-nums',
                cell: (row) => formatQuotaWithCurrency(row.used_quota),
              },
              {
                id: 'risk',
                header: t('Risk'),
                cell: (row) => riskLabel(row.risk_flag),
              },
            ]}
          />
          <PageSwitcher
            page={page}
            total={query.data?.total ?? 0}
            pageSize={SITE_ADMIN_PAGE_SIZE}
            onPageChange={setPage}
          />
        </>
      )}
    </ContentSection>
  )
}
