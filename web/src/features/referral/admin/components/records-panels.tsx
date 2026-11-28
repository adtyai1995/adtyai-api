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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import {
  auditSnippet,
  referralAuditActionLabel,
} from '@/lib/audit-labels'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'

import {
  ADMIN_REFERRAL_PAGE_SIZE,
  adminReferralKeys,
  getReferralAuditLogs,
} from '../api'

/** Referral admin actions: withdrawal reviews, affiliate changes, rate changes. */
export function AuditLogPanel() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useAuthQuery({
    queryKey: adminReferralKeys.list('audit-logs', { page }),
    queryFn: () => getReferralAuditLogs({ p: page }),
    placeholderData: keepPreviousData,
  })
  const rows = Array.isArray(query.data?.items) ? query.data.items : []
  return (
    <ContentSection
      title={t('Admin activity')}
      description={t(
        'Who reviewed withdrawals, changed affiliates, adjusted commission or changed the withdrawal rate.'
      )}
    >
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isPending ? (
        <LoadingState />
      ) : (
        <>
          <StaticDataTable
            tableClassName='min-w-[900px]'
            tableProps={{ 'aria-label': t('Admin activity') }}
            data={rows}
            getRowKey={(row) => String(row.id)}
            emptyContent={
              <EmptyState className='min-h-24' title={t('No records')} />
            }
            columns={[
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => formatTimestamp(row.created_at),
              },
              {
                id: 'action',
                header: t('Action'),
                cell: (row) => referralAuditActionLabel(t, row.action),
              },
              {
                id: 'admin',
                header: t('Operator'),
                cellClassName: 'tabular-nums',
                cell: (row) =>
                  row.admin_user_id
                    ? formatUserIdentity(row.admin_user_id, row.admin_username)
                    : '—',
              },
              {
                id: 'target',
                header: t('Target'),
                cellClassName: 'tabular-nums',
                cell: (row) =>
                  row.target_user_id
                    ? formatUserIdentity(
                        row.target_user_id,
                        row.target_username
                      )
                    : '—',
              },
              {
                id: 'reason',
                header: t('Reason'),
                cell: (row) => (
                  <span className='text-xs break-words'>
                    {row.reason || '—'}
                  </span>
                ),
              },
              {
                id: 'change',
                header: t('Change'),
                cell: (row) => {
                  const before = auditSnippet(row.old_value)
                  const after = auditSnippet(row.new_value)
                  if (!before && !after) return '—'
                  return (
                    <code
                      className='text-muted-foreground font-mono text-xs break-all'
                      title={`${row.old_value} → ${row.new_value}`}
                    >
                      {before ? `${before} → ` : ''}
                      {after}
                    </code>
                  )
                },
              },
              {
                id: 'ip',
                header: t('IP'),
                cell: (row) => (
                  <span className='font-mono text-xs'>{row.ip || '—'}</span>
                ),
              },
            ]}
          />
          <PageSwitcher
            page={page}
            total={Number(query.data?.total) || 0}
            pageSize={ADMIN_REFERRAL_PAGE_SIZE}
            onPageChange={setPage}
          />
        </>
      )}
    </ContentSection>
  )
}
