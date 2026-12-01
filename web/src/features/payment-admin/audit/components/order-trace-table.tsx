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

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { toIntlLocale } from '@/i18n/languages'
import { financialDisplayText, mentionsRefund } from '@/lib/finance-display'
import { formatNumber, formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'

import type { OrderTraceEntry } from '../api'
import { traceLabelKey } from '../trace-labels'

export function OrderTraceTable(props: { entries: OrderTraceEntry[] }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <StaticDataTable
      data={props.entries}
      getRowKey={(entry) =>
        `${entry.id}:${entry.reference}:${entry.created_at}`
      }
      tableProps={{ 'aria-label': t('Trace records') }}
      tableClassName='min-w-[900px]'
      emptyContent={
        <EmptyState title={t('No linked records')} className='min-h-32' />
      }
      columns={[
        {
          id: 'time',
          header: t('Time'),
          cell: (entry) => formatTimestamp(entry.created_at),
        },
        {
          id: 'type',
          header: t('Type'),
          cell: (entry) => (
            <div className='flex flex-col'>
              <span>{t(traceLabelKey(entry.kind))}</span>
              <span className='text-muted-foreground'>
                {entry.source && t(traceLabelKey(entry.source))} ·{' '}
                {entry.status && t(traceLabelKey(entry.status))}
              </span>
            </div>
          ),
        },
        {
          id: 'amount',
          header: t('Amount'),
          cell: (entry) => (
            <div className='flex flex-col'>
              <span>
                {entry.amount === undefined
                  ? '-'
                  : `${entry.amount} ${entry.currency || ''}`}
              </span>
              {entry.delta_quota !== undefined && (
                <span>
                  {t('Quota change')}: {formatNumber(entry.delta_quota, locale)}
                </span>
              )}
              {entry.balance_before !== undefined && (
                <span>
                  {entry.balance_before} → {entry.balance_after}
                </span>
              )}
              {entry.pending_delta !== undefined && (
                <span>
                  {t('Pending')}: {entry.pending_delta} · {t('Available')}:{' '}
                  {entry.available_delta} · {t('Frozen amount')}:{' '}
                  {entry.frozen_delta} · {t('Withdrawn')}:{' '}
                  {entry.withdrawn_delta}
                </span>
              )}
            </div>
          ),
        },
        {
          id: 'reference',
          header: t('Reference'),
          cell: (entry) => (
            <div className='max-w-xs break-all'>
              <span>
                {financialDisplayText(entry.reference, `#${entry.id}`)}
              </span>
              {entry.operator_id !== undefined && entry.operator_id > 0 && (
                <p className='tabular-nums'>
                  {t('Operator')}:{' '}
                  {formatUserIdentity(
                    entry.operator_id,
                    entry.operator_username
                  )}
                </p>
              )}
              {entry.note &&
                (entry.kind === 'Financial review' ||
                  !mentionsRefund(entry.note)) && (
                  <p className='text-muted-foreground whitespace-pre-wrap'>
                    {entry.note}
                  </p>
                )}
              {entry.proof && (
                <p className='whitespace-pre-wrap'>
                  {t('Payment proof')}: {entry.proof}
                </p>
              )}
            </div>
          ),
        },
      ]}
    />
  )
}
