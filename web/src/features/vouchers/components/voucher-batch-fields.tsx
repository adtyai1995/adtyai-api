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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { cn } from '@/lib/utils'

import {
  VOUCHER_BATCH_MAX_COUNT,
  VOUCHER_BATCH_MIN_COUNT,
  type VoucherBatchTotalSummary,
} from '../export'

export function VoucherBatchFields(props: {
  idPrefix: string
  amount: string
  count: string
  reason: string
  summary: VoucherBatchTotalSummary
  amountPlaceholder: string
  reasonPlaceholder: string
  layout?: 'inline' | 'grid'
  surface?: 'muted' | 'bordered'
  maxWidthClassName?: string
  disabled?: boolean
  afterSummarySlot?: ReactNode
  onAmountChange: (value: string) => void
  onCountChange: (value: string) => void
  onReasonChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const isGrid = props.layout === 'grid'
  const isBordered = props.surface === 'bordered'
  const mutedTextClass = isBordered ? 'text-muted-foreground' : 'text-dim'
  const invalidHint = props.summary.validCount
    ? t('Enter a positive USD amount')
    : t('Quantity must be an integer between 1 and 100')

  return (
    <>
      <div
        className={
          isGrid ? 'grid gap-3 sm:grid-cols-2' : 'flex flex-wrap gap-4'
        }
      >
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${props.idPrefix}-amount`}>
            {t('Amount (USD)')}
          </Label>
          <Input
            id={`${props.idPrefix}-amount`}
            className={isGrid ? undefined : 'w-40'}
            inputMode='decimal'
            placeholder={props.amountPlaceholder}
            disabled={props.disabled}
            value={props.amount}
            onChange={(event) => props.onAmountChange(event.target.value)}
          />
        </div>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${props.idPrefix}-count`}>
            {t('Quantity (1-100)')}
          </Label>
          <Input
            id={`${props.idPrefix}-count`}
            className={isGrid ? undefined : 'w-32'}
            type='number'
            inputMode='numeric'
            min={VOUCHER_BATCH_MIN_COUNT}
            max={VOUCHER_BATCH_MAX_COUNT}
            step={1}
            disabled={props.disabled}
            value={props.count}
            onChange={(event) => props.onCountChange(event.target.value)}
          />
        </div>
      </div>

      <div
        className={cn(
          'flex flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2 text-xs',
          isBordered ? 'bg-muted/40 border-border border' : 'bg-muted/50',
          props.maxWidthClassName
        )}
      >
        <span className={mutedTextClass}>{t('Batch total preview')}</span>
        {props.summary.valid ? (
          <span className='font-semibold tabular-nums'>
            {t('{{count}} × ${{unit}} = ${{total}} USD', {
              count: props.summary.count,
              unit: props.summary.unitAmountUsd,
              total: props.summary.totalAmountUsd,
            })}
          </span>
        ) : (
          <span className={mutedTextClass}>{invalidHint}</span>
        )}
      </div>

      {props.afterSummarySlot}

      <div className={cn('flex flex-col gap-1.5', props.maxWidthClassName)}>
        <Label htmlFor={`${props.idPrefix}-reason`}>{t('Reason')}</Label>
        <Input
          id={`${props.idPrefix}-reason`}
          maxLength={200}
          placeholder={props.reasonPlaceholder}
          disabled={props.disabled}
          value={props.reason}
          onChange={(event) => props.onReasonChange(event.target.value)}
        />
      </div>
    </>
  )
}
