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
import { X } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { PageSwitcher } from '@/components/data-table'
import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { formatUsd } from '@/lib/money-bigint'

export type CommissionRiskActionKind = 'release' | 'void'

export type CommissionRiskPendingState = {
  id: number
  amountUsd: number
  action: CommissionRiskActionKind
  description?: string
}

type ReferralCommissionsShellProps<T extends { id: number }> = {
  className?: string
  tableClassName?: string
  headerContent?: ReactNode
  searchPlaceholder: string
  allStatusesLabel: string
  statusSelectClassName?: string
  statusOptions: ReadonlyArray<{ value: string; label: string }>
  status: string
  search: string
  onStatusChange: (status: string) => void
  onSearchChange: (search: string) => void
  affiliateFilter?: { userId?: number; username?: string } | null
  onClearAffiliateFilter: () => void
  rows: T[]
  columns: StaticDataTableColumn<T>[]
  total: number
  page: number
  pageSize: number
  onPageChange: (page: number) => void
  isPending: boolean
  isError: boolean
  onRetry: () => void
  locale: string | undefined
  riskReasonInputId: string
  pendingRiskAction: CommissionRiskPendingState | null
  riskActionPending: boolean
  onCloseRiskAction: () => void
  onConfirmRiskAction: (input: {
    id: number
    action: CommissionRiskActionKind
    reason: string
  }) => void
}

export function ReferralCommissionsShell<T extends { id: number }>({
  className = 'flex flex-col gap-3',
  tableClassName = 'min-w-[1040px]',
  headerContent,
  searchPlaceholder,
  allStatusesLabel,
  statusSelectClassName,
  statusOptions,
  status,
  search,
  onStatusChange,
  onSearchChange,
  affiliateFilter,
  onClearAffiliateFilter,
  rows,
  columns,
  total,
  page,
  pageSize,
  onPageChange,
  isPending,
  isError,
  onRetry,
  locale,
  riskReasonInputId,
  pendingRiskAction,
  riskActionPending,
  onCloseRiskAction,
  onConfirmRiskAction,
}: ReferralCommissionsShellProps<T>) {
  const { t } = useTranslation()
  const [keyword, setKeyword] = useState(search)
  const [actionReason, setActionReason] = useState('')

  let pendingActionDesc = ''
  if (pendingRiskAction) {
    if (pendingRiskAction.description) {
      pendingActionDesc = pendingRiskAction.description
    } else {
      const amount = formatUsd(pendingRiskAction.amountUsd, locale)
      pendingActionDesc =
        pendingRiskAction.action === 'release'
          ? t(
              'Release this risk-held commission ({{amount}}) into withdrawable balance?',
              { amount }
            )
          : t(
              'Permanently void this risk-held commission ({{amount}})? This cannot be undone.',
              { amount }
            )
    }
  }

  return (
    <div className={className}>
      {headerContent}
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <form
          className='flex flex-wrap items-center gap-2'
          onSubmit={(event) => {
            event.preventDefault()
            onSearchChange(keyword.trim())
            onPageChange(1)
          }}
        >
          <Input
            className='w-72'
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
            placeholder={searchPlaceholder}
            aria-label={t('Search')}
          />
          <Button variant='brand' type='submit'>
            {t('Search')}
          </Button>
          {search !== '' && (
            <Button
              type='button'
              variant='outline'
              onClick={() => {
                setKeyword('')
                onSearchChange('')
                onPageChange(1)
              }}
            >
              {t('Reset')}
            </Button>
          )}
        </form>
        <NativeSelect
          className={statusSelectClassName}
          aria-label={t('Status')}
          value={status}
          onChange={(event) => {
            onStatusChange(event.target.value)
            onPageChange(1)
          }}
        >
          <NativeSelectOption value=''>{allStatusesLabel}</NativeSelectOption>
          {statusOptions.map((opt) => (
            <NativeSelectOption key={opt.value} value={opt.value}>
              {opt.label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>

      {affiliateFilter && (
        <div className='flex flex-wrap items-center gap-2'>
          <Badge variant='secondary' className='gap-1.5 py-1 pr-1.5 pl-2.5'>
            <span className='tabular-nums'>
              {t('Affiliate')}:{' '}
              {formatUserIdentity(
                affiliateFilter.userId,
                affiliateFilter.username
              )}
            </span>
            <button
              type='button'
              className='hover:bg-muted-foreground/20 inline-flex size-4 items-center justify-center rounded-sm transition-colors'
              aria-label={t('Clear filter')}
              onClick={() => {
                onClearAffiliateFilter()
                onPageChange(1)
              }}
            >
              <X className='size-3' aria-hidden='true' />
            </button>
          </Badge>
        </div>
      )}

      {isError && <ErrorState onRetry={onRetry} />}
      {isPending ? (
        <LoadingState />
      ) : (
        <>
          <StaticDataTable
            tableClassName={tableClassName}
            tableProps={{ 'aria-label': t('Commission details') }}
            data={rows}
            getRowKey={(row) => String(row.id)}
            emptyContent={
              <EmptyState className='min-h-32' title={t('No commission yet')} />
            }
            columns={columns}
          />
          <PageSwitcher
            page={page}
            total={total}
            pageSize={pageSize}
            onPageChange={onPageChange}
          />
        </>
      )}

      <ConfirmDialog
        open={pendingRiskAction !== null}
        onOpenChange={(open) => {
          if (!open && !riskActionPending) {
            setActionReason('')
            onCloseRiskAction()
          }
        }}
        title={
          pendingRiskAction?.action === 'release'
            ? t('Release commission')
            : t('Void commission')
        }
        desc={pendingActionDesc}
        destructive={pendingRiskAction?.action === 'void'}
        confirmText={
          pendingRiskAction?.action === 'release' ? t('Release') : t('Void')
        }
        isLoading={riskActionPending}
        handleConfirm={() => {
          if (!pendingRiskAction) return
          onConfirmRiskAction({
            id: pendingRiskAction.id,
            action: pendingRiskAction.action,
            reason: actionReason,
          })
          setActionReason('')
        }}
      >
        <div className='space-y-2 py-2'>
          <Label htmlFor={riskReasonInputId}>{t('Reason (optional)')}</Label>
          <Input
            id={riskReasonInputId}
            value={actionReason}
            disabled={riskActionPending}
            onChange={(event) => setActionReason(event.target.value)}
          />
        </div>
      </ConfirmDialog>
    </div>
  )
}
