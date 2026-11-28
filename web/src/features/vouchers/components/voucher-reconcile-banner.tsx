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

import { Button } from '@/components/ui/button'

import type { VoucherBatchIssued } from '../api'

export function VoucherReconcileBanner(props: {
  reconciled: VoucherBatchIssued
  testId: string
  surface?: 'muted' | 'bordered'
  cancelPending: boolean
  disableCancel?: boolean
  onCancelSingle: (id: number) => void
  onPrepareReplacement: () => void
  onFilterBatch?: (batchNo: string) => void
}) {
  const { t } = useTranslation()
  const replayedCount =
    props.reconciled.count ?? props.reconciled.items?.length ?? 1
  const isBatchReplay = replayedCount > 1
  const containerClass =
    props.surface === 'bordered'
      ? 'border-border bg-muted/40 flex flex-col gap-2 rounded-md border p-3 text-sm'
      : 'bg-muted/50 flex flex-col gap-2 rounded-lg p-3 text-sm'
  const canCancelSingle =
    props.reconciled.id > 0 &&
    (!props.reconciled.status ||
      props.reconciled.status === 'pending' ||
      props.reconciled.status === 'frozen')

  const batchReplayMessage = props.reconciled.batch_no
    ? t(
        'Previous issuance request already created batch {{batchNo}} ({{count}} codes). Full codes are shown once. Filter by this batch number in the list below to manage or cancel them.',
        {
          batchNo: props.reconciled.batch_no,
          count: replayedCount,
        }
      )
    : t(
        'Previous issuance request already created {{count}} codes. Full codes are shown once. Manage or cancel them in the list below.',
        { count: replayedCount }
      )

  return (
    <div role='status' data-testid={props.testId} className={containerClass}>
      {isBatchReplay ? (
        <>
          <p>{batchReplayMessage}</p>
          <div className='flex flex-wrap gap-2'>
            {props.onFilterBatch && props.reconciled.batch_no && (
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => {
                  if (props.onFilterBatch && props.reconciled.batch_no) {
                    props.onFilterBatch(props.reconciled.batch_no)
                  }
                }}
              >
                {t('Filter this batch')}
              </Button>
            )}
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={props.onPrepareReplacement}
            >
              {t('Prepare replacement batch')}
            </Button>
          </div>
        </>
      ) : (
        <>
          <p>
            {t(
              'Previous issuance request already created code #{{id}} (tail {{tail}}). Full codes are shown once.',
              {
                id: props.reconciled.id,
                tail: props.reconciled.code_tail,
              }
            )}
          </p>
          <div className='flex flex-wrap gap-2'>
            {canCancelSingle && (
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={props.cancelPending || props.disableCancel}
                onClick={() => props.onCancelSingle(props.reconciled.id)}
              >
                {t('Cancel code and replace')}
              </Button>
            )}
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={props.onPrepareReplacement}
            >
              {t('Prepare replacement code')}
            </Button>
          </div>
        </>
      )}
    </div>
  )
}
