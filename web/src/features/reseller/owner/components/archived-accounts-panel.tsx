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
import { ContentSection, SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useAuthQuery } from '@/hooks/use-auth-query'

import {
  getArchivedSites,
  getArchivedWebsiteDomains,
  removeArchivedDomain,
  getOwnerEarnings,
  siteOwnerKeys,
  OWNER_PAGE_SIZE,
} from '../api'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import { earningKindLabel } from '../lib/site-owner'
import { SettlementSheetPanel } from './settlement-sheet-panel'
import { WithdrawalPanel } from './withdrawal-panel'

function ArchiveLedger({ siteId }: { siteId: number }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const earnings = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-earnings', { siteId, page }),
    queryFn: () => getOwnerEarnings(page, '', siteId),
  })
  const data = earnings.data
  if (!data) {
    return earnings.isError ? (
      <ErrorState onRetry={() => void earnings.refetch()} />
    ) : (
      <LoadingState />
    )
  }
  const summaryItems = [
    {
      label: t('Pending settlement'),
      value: data.balances.pending_usd,
    },
    {
      label: t('Withdrawable'),
      value: data.balances.requires_review ? '—' : data.balances.available_usd,
    },
    {
      label: t('Frozen'),
      value: data.balances.requires_review ? '—' : data.balances.frozen_usd,
    },
    {
      label: t('Withdrawn'),
      value: data.balances.withdrawn_usd,
    },
  ]
  return (
    <ContentSection title={`${t('Earnings')} (USD)`}>
      <div className='space-y-4'>
        {data.balances.requires_review && (
          <Alert>
            <AlertDescription>
              {t(
                'Contact the platform to reconcile this historical site account'
              )}
            </AlertDescription>
          </Alert>
        )}
        <dl className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
          {summaryItems.map(({ label, value }) => (
            <div
              key={label}
              className='bg-muted/40 rounded-lg border px-4 py-3'
            >
              <dt className='text-muted-foreground text-xs'>{label}</dt>
              <dd className='mt-1 text-base font-semibold tabular-nums'>
                {value}
              </dd>
            </div>
          ))}
        </dl>
        <StaticDataTable
          data={data.page.items ?? []}
          getRowKey={(row) => row.id}
          emptyContent={t('No data yet')}
          columns={[
            {
              id: 'date',
              header: t('Date'),
              cellClassName: 'tabular-nums',
              cell: (row) => row.day,
            },
            {
              id: 'type',
              header: t('Type'),
              cell: (row) => earningKindLabel(t, row.kind),
            },
            {
              id: 'earning',
              header: `${t('Earnings')} (USD)`,
              className: 'text-right',
              cellClassName: 'text-right tabular-nums',
              cell: (row) => row.earning_usd,
            },
          ]}
        />
        <PageSwitcher
          page={page}
          pageSize={OWNER_PAGE_SIZE}
          total={data.page.total}
          onPageChange={setPage}
        />
      </div>
    </ContentSection>
  )
}

function ArchivedDomains({ siteId }: { siteId: number }) {
  const { t } = useTranslation()
  const domains = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-domains', { siteId }),
    queryFn: () => getArchivedWebsiteDomains(siteId),
  })
  const remove = useVerifiedOwnerMutation<number>({
    action: 'domain.delete',
    target: (id) => id,
    run: (id, proof) => removeArchivedDomain(siteId, id, proof),
    successMessage: t('Deleted successfully'),
  })
  if (domains.isError) {
    return <ErrorState onRetry={() => void domains.refetch()} />
  }
  if (!domains.data?.length) return null
  return (
    <ContentSection title={t('Custom domains')}>
      <ul className='divide-y rounded-lg border'>
        {domains.data.map((domain) => (
          <li
            key={domain.id}
            className='flex flex-wrap items-center justify-between gap-3 px-4 py-3'
          >
            <span className='font-mono text-sm break-all'>
              {domain.hostname}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={remove.isPending}
              onClick={() => remove.mutate(domain.id)}
            >
              {t('Remove domain')}
            </Button>
          </li>
        ))}
      </ul>
    </ContentSection>
  )
}

export function ArchivedAccountsPanel() {
  const { t } = useTranslation()
  const [selected, setSelected] = useState(0)
  const sites = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-sites', {}),
    queryFn: getArchivedSites,
  })
  const siteId = selected || sites.data?.[0]?.id
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Historical site accounts')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {sites.isError && <ErrorState onRetry={() => void sites.refetch()} />}
        {sites.isPending && <LoadingState />}
        {sites.data && !sites.data.length && (
          <EmptyState title={t('No data yet')} />
        )}
        {siteId && (
          <div className='flex max-w-4xl flex-col gap-6' key={siteId}>
            <NativeSelect
              aria-label={t('Site')}
              value={String(siteId)}
              onChange={(e) => setSelected(Number(e.target.value))}
            >
              {sites.data?.map((site) => (
                <NativeSelectOption value={site.id} key={site.id}>
                  {site.subdomain}.{site.root_domain}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <ArchivedDomains siteId={siteId} />
            <ArchiveLedger siteId={siteId} />
            <WithdrawalPanel key={siteId} siteId={siteId} />
            <SettlementSheetPanel siteId={siteId} />
          </div>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
