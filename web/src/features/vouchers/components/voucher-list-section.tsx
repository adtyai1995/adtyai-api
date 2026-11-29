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
import { RefreshCw } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { PageSwitcher } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { VoucherListItem } from '../api'
import { VOUCHER_STATUSES, voucherStatusLabel } from '../voucher-labels'
import { VoucherListTable } from '../voucher-list-table'

type VoucherListSectionProps = {
  title: string
  description: string
  tableLabel?: string
  rows: VoucherListItem[]
  total: number
  page: number
  pageSize: number
  isPending: boolean
  isFetching: boolean
  isError: boolean
  busy: boolean
  batchNoFilter: string
  statusFilter: string
  batchInputClassName?: string
  extraFilters?: ReactNode
  showSource?: boolean
  showTargetSite?: boolean
  formatTargetSite?: (siteId: number) => string
  onBatchNoFilterChange: (value: string) => void
  onStatusFilterChange: (value: string) => void
  onPageChange: (page: number) => void
  onRefetch: () => void
  onFreeze: (voucher: VoucherListItem) => void
  onCancel: (voucher: VoucherListItem) => void
}

export function VoucherListSection({
  title,
  description,
  tableLabel,
  rows,
  total,
  page,
  pageSize,
  isPending,
  isFetching,
  isError,
  busy,
  batchNoFilter,
  statusFilter,
  batchInputClassName = 'w-40',
  extraFilters,
  showSource,
  showTargetSite,
  formatTargetSite,
  onBatchNoFilterChange,
  onStatusFilterChange,
  onPageChange,
  onRefetch,
  onFreeze,
  onCancel,
}: VoucherListSectionProps) {
  const { t } = useTranslation()

  return (
    <ContentSection
      title={title}
      description={description}
      actions={
        <>
          {extraFilters}
          <Input
            aria-label={t('Batch number')}
            placeholder={t('Filter by batch number')}
            className={batchInputClassName}
            value={batchNoFilter}
            onChange={(event) => {
              onBatchNoFilterChange(event.target.value)
              onPageChange(1)
            }}
          />
          <NativeSelect
            aria-label={t('Status')}
            value={statusFilter}
            onChange={(event) => {
              onStatusFilterChange(event.target.value)
              onPageChange(1)
            }}
          >
            <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
            {VOUCHER_STATUSES.map((value) => (
              <NativeSelectOption key={value} value={value}>
                {voucherStatusLabel(t, value)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={isFetching}
            onClick={onRefetch}
          >
            <RefreshCw
              className={isFetching ? 'size-3.5 animate-spin' : 'size-3.5'}
              aria-hidden='true'
            />
            {t('Refresh')}
          </Button>
        </>
      }
    >
      {isError && <ErrorState onRetry={onRefetch} />}
      {isPending ? (
        <LoadingState />
      ) : (
        <>
          <VoucherListTable
            label={tableLabel ?? title}
            rows={rows}
            busy={busy}
            showSource={showSource}
            showTargetSite={showTargetSite}
            formatTargetSite={formatTargetSite}
            onFreeze={onFreeze}
            onCancel={onCancel}
          />
          <PageSwitcher
            page={page}
            total={total}
            pageSize={pageSize}
            onPageChange={onPageChange}
          />
        </>
      )}
    </ContentSection>
  )
}
