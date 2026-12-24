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

import { PageSwitcher, StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { labelOf, LEDGER_TYPE_LABELS } from '@/features/teams/admin/labels'
import {
  methodLabel,
  ORDER_STATUS_LABELS,
  ORDER_STATUS_VARIANTS,
} from '@/features/wallet/adty/lib/methods'
import type { AdtyPage } from '@/features/wallet/adty/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { financialDisplayText } from '@/lib/finance-display'
import { formatQuota, formatTimestamp } from '@/lib/format'
import { formatUsd, formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  canResumeTeamOrder,
  resolveTeamTopupStatus,
  TEAM_LEDGER_PAGE_SIZE,
  type TeamLedgerRow,
  type TeamTopupRow,
} from './team-types'

type TeamBillingSectionProps = {
  teamId: number
  isActive: boolean
  pending: boolean
  teamTopups?: AdtyPage<TeamTopupRow>
  onTopupPageChange: (page: number) => void
  teamTopupsLoading: boolean
  teamTopupsError: boolean
  onRetryTeamTopups: () => Promise<unknown> | void
  activePendingTradeNos: ReadonlySet<string>
  nowSec: number
  onResumeOrder: (order: TeamTopupRow) => void
  onCancelOrder: (tradeNo: string) => void
}

/** Leader-only team top-up history table and paginated shared balance ledger. */
export function TeamBillingSection(props: TeamBillingSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [ledgerPage, setLedgerPage] = useState(1)

  const teamLedgers = useAuthQuery({
    queryKey: ['adty-team', 'ledgers', props.teamId, ledgerPage],
    enabled: Boolean(props.teamId),
    queryFn: async () => {
      const { data } = await api.get<{
        success: boolean
        data: {
          items: TeamLedgerRow[]
          total: number
          page: number
          page_size: number
        }
      }>(`/api/adty/teams/${props.teamId}/ledgers`, {
        params: { p: ledgerPage, page_size: TEAM_LEDGER_PAGE_SIZE },
      })
      return requireServerSuccess(data).data
    },
  })

  return (
    <>
      <div className='flex flex-col gap-3'>
        <h3 className='text-sm font-medium'>{t('Team top-up history')}</h3>
        {props.teamTopupsError && (
          <ErrorState onRetry={() => void props.onRetryTeamTopups()} />
        )}
        {!props.teamTopupsError && (
          <StaticDataTable
            tableClassName='min-w-[680px]'
            tableProps={{ 'aria-label': t('Team top-up history') }}
            data={props.teamTopups?.items ?? []}
            getRowKey={(row) => row.trade_no}
            emptyContent={
              <EmptyState
                className='min-h-24'
                title={
                  props.teamTopupsLoading
                    ? t('Loading...')
                    : t('No top-ups yet')
                }
              />
            }
            columns={[
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => {
                  const ts = row.created_at ?? row.create_time ?? 0
                  return ts > 0 ? formatTimestamp(ts) : '—'
                },
              },
              {
                id: 'method',
                header: t('Payment method'),
                cell: (row) => row.method_label || t(methodLabel(row.method)),
              },
              {
                id: 'amount',
                header: t('Amount'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => formatUsd(Number(row.face_usd), locale),
              },
              {
                id: 'paid',
                header: t('Paid'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => {
                  const curr = (
                    row.paid_currency ||
                    row.pay_currency ||
                    ''
                  ).toUpperCase()
                  if (curr === 'CNY') {
                    return formatUsd(Number(row.face_usd), locale)
                  }
                  const paid = Number(row.paid_amount)
                  const val = paid > 0 ? row.paid_amount : row.pay_amount
                  if (!val || !curr) return '—'
                  if (curr === 'USD') {
                    return formatUsd(Number(val), locale)
                  }
                  if (curr === 'USDT') {
                    const units = parseUsdUnits(String(val), {
                      overflow: 'truncate',
                    })
                    return units !== null
                      ? `${formatUsdUnits(units, { minFractionDigits: 2 })} USDT`
                      : `${val} USDT`
                  }
                  return `${val} ${curr}`
                },
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => {
                  const rowStatus = resolveTeamTopupStatus(
                    row,
                    props.activePendingTradeNos,
                    props.nowSec
                  )
                  const confirming = rowStatus === 'pending' && row.confirming
                  return (
                    <StatusBadge
                      label={
                        confirming
                          ? t('Waiting for on-chain confirmation')
                          : t(ORDER_STATUS_LABELS[rowStatus] ?? rowStatus)
                      }
                      variant={
                        confirming
                          ? 'info'
                          : (ORDER_STATUS_VARIANTS[rowStatus] ?? 'neutral')
                      }
                      copyable={false}
                    />
                  )
                },
              },
              {
                id: 'trade_no',
                header: t('Order number'),
                cell: (row) => (
                  <code className='font-mono text-xs'>{row.trade_no}</code>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row) => {
                  const rowStatus = resolveTeamTopupStatus(
                    row,
                    props.activePendingTradeNos,
                    props.nowSec
                  )
                  const actionable =
                    props.isActive &&
                    rowStatus === 'pending' &&
                    (!row.expire_at || row.expire_at > props.nowSec)
                  if (!actionable) return null
                  if (row.confirming) {
                    return (
                      <Button
                        type='button'
                        size='sm'
                        variant='outline'
                        onClick={() => void props.onRetryTeamTopups()}
                      >
                        {t('Refresh')}
                      </Button>
                    )
                  }
                  const canResume = canResumeTeamOrder(row)
                  return (
                    <div className='flex items-center justify-end gap-1.5 whitespace-nowrap'>
                      {canResume && (
                        <Button
                          type='button'
                          size='sm'
                          disabled={props.pending}
                          onClick={() => props.onResumeOrder(row)}
                        >
                          {t('Continue payment')}
                        </Button>
                      )}
                      <Button
                        type='button'
                        size='sm'
                        variant='outline'
                        disabled={props.pending}
                        onClick={() => props.onCancelOrder(row.trade_no)}
                      >
                        {t('Cancel')}
                      </Button>
                    </div>
                  )
                },
              },
            ]}
          />
        )}
        {props.teamTopups && (
          <PageSwitcher
            page={props.teamTopups.page}
            total={props.teamTopups.total}
            pageSize={props.teamTopups.page_size}
            onPageChange={props.onTopupPageChange}
          />
        )}
      </div>
      <div className='flex flex-col gap-3'>
        <h3 className='text-sm font-medium'>{t('Shared balance ledger')}</h3>
        {teamLedgers.isError && (
          <ErrorState onRetry={() => void teamLedgers.refetch()} />
        )}
        {!teamLedgers.isError && (
          <>
            <StaticDataTable
              tableClassName='min-w-[600px]'
              tableProps={{ 'aria-label': t('Shared balance ledger') }}
              data={teamLedgers.data?.items ?? []}
              getRowKey={(row) => String(row.id)}
              emptyContent={
                <EmptyState
                  className='min-h-24'
                  title={
                    teamLedgers.isLoading
                      ? t('Loading...')
                      : t('No ledger entries yet')
                  }
                />
              }
              columns={[
                {
                  id: 'time',
                  header: t('Time'),
                  cell: (row) =>
                    row.created_at > 0 ? formatTimestamp(row.created_at) : '—',
                },
                {
                  id: 'type',
                  header: t('Type'),
                  cell: (row) => labelOf(t, LEDGER_TYPE_LABELS, row.type),
                },
                {
                  id: 'delta',
                  header: t('Change'),
                  className: 'text-right',
                  cellClassName: 'text-right tabular-nums',
                  cell: (row) =>
                    `${row.delta_quota > 0 ? '+' : ''}${formatQuota(row.delta_quota)}`,
                },
                {
                  id: 'balance_after',
                  header: t('Balance after'),
                  className: 'text-right',
                  cellClassName: 'text-right tabular-nums',
                  cell: (row) => formatQuota(row.balance_after),
                },
                {
                  id: 'ref',
                  header: t('Reference'),
                  cell: (row) => (
                    <code className='font-mono text-xs'>
                      {financialDisplayText(row.ref_id, '—')}
                    </code>
                  ),
                },
              ]}
            />
            <PageSwitcher
              page={ledgerPage}
              total={teamLedgers.data?.total ?? 0}
              pageSize={TEAM_LEDGER_PAGE_SIZE}
              onPageChange={setLedgerPage}
            />
          </>
        )}
      </div>
    </>
  )
}
