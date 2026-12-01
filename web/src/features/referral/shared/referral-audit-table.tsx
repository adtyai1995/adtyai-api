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
import { useTranslation } from 'react-i18next'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { auditSnippet } from '@/lib/audit-labels'
import { financialDisplayText } from '@/lib/finance-display'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'

export type ReferralAuditRow = {
  id: number
  created_at: number
  action: string
  operatorId?: number
  operatorUsername?: string
  targetUserId?: number
  targetUsername?: string
  reason?: string
  old_value?: string
  new_value?: string
  ip?: string
}

type ReferralAuditTableProps = {
  rows: ReferralAuditRow[]
  total: number
  page: number
  pageSize: number
  isPending: boolean
  isError: boolean
  onRetry: () => void
  onPageChange: (page: number) => void
  formatAction: (action: string) => string
}

export function ReferralAuditTable({
  rows,
  total,
  page,
  pageSize,
  isPending,
  isError,
  onRetry,
  onPageChange,
  formatAction,
}: ReferralAuditTableProps) {
  const { t } = useTranslation()

  return (
    <>
      {isError && <ErrorState onRetry={onRetry} />}
      {isPending ? (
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
                cell: (row) =>
                  financialDisplayText(
                    formatAction(row.action),
                    t('Financial adjustment')
                  ),
              },
              {
                id: 'operator',
                header: t('Operator'),
                cellClassName: 'tabular-nums',
                cell: (row) =>
                  row.operatorId
                    ? formatUserIdentity(row.operatorId, row.operatorUsername)
                    : '—',
              },
              {
                id: 'target',
                header: t('Target'),
                cellClassName: 'tabular-nums',
                cell: (row) =>
                  row.targetUserId
                    ? formatUserIdentity(row.targetUserId, row.targetUsername)
                    : '—',
              },
              {
                id: 'reason',
                header: t('Reason'),
                cell: (row) => (
                  <span className='text-xs break-words'>
                    {financialDisplayText(row.reason, '—')}
                  </span>
                ),
              },
              {
                id: 'change',
                header: t('Change'),
                cell: (row) => {
                  const oldValue = financialDisplayText(row.old_value)
                  const newValue = financialDisplayText(row.new_value)
                  const before = auditSnippet(oldValue)
                  const after = auditSnippet(newValue)
                  if (!before && !after) return '—'
                  return (
                    <code
                      className='text-muted-foreground font-mono text-xs break-all'
                      title={`${oldValue} → ${newValue}`}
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
            total={total}
            pageSize={pageSize}
            onPageChange={onPageChange}
          />
        </>
      )}
    </>
  )
}
