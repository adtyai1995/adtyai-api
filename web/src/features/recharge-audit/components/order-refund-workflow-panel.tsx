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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import type { ManualRefundRecord } from '../api'
import {
  manualRefundPayoutStatusLabel,
  manualRefundStatusLabel,
} from '../trace-labels'
import type { ManualRefundStep } from './order-action-helpers'

export interface RefundWorkflowPanelProps {
  refunds: ManualRefundRecord[]
  selected: ManualRefundRecord | undefined
  onSelectRefundId: (refundId: string) => void
  terminationDescription: string
  terminationResult: string
  stepPending: boolean
  onRunStep: (step: ManualRefundStep) => void
  terminateOpen: boolean
  onTerminateOpenChange: (open: boolean) => void
  terminateNote: string
  onTerminateNoteChange: (value: string) => void
  payoutCurrency: string
  onPayoutCurrencyChange: (value: string) => void
  payoutAmount: string
  onPayoutAmountChange: (value: string) => void
  payoutAt: string
  onPayoutAtChange: (value: string) => void
  payoutVoucher: string
  onPayoutVoucherChange: (value: string) => void
  payoutStatus: string
  onPayoutStatusChange: (value: string) => void
  needsPayoutRetryKey: boolean
  payoutConflict: boolean
  onRegeneratePayoutKey: () => void
}

export function RefundWorkflowPanel(props: RefundWorkflowPanelProps) {
  const { t } = useTranslation()
  const selected = props.selected

  const canStep = (ready: boolean) =>
    Boolean(selected) &&
    ready &&
    !props.stepPending &&
    selected?.status !== 'completed' &&
    selected?.status !== 'terminated'

  const selectedHasReconcileOrphan = (selected?.reconcile_orphan_id ?? 0) > 0
  const payoutReadyForComplete = selectedHasReconcileOrphan
    ? selected?.payout_status !== 'unknown'
    : selected?.payout_status === 'success'
  const isUnknownPayout = selected?.payout_status === 'unknown'
  const canTerminate =
    selected?.payout_status !== 'success' && !isUnknownPayout

  return (
    <div className='space-y-2'>
      <Label htmlFor='refund-select'>{t('Refund applications')}</Label>
      <NativeSelect
        id='refund-select'
        className='w-full'
        value={selected?.refund_id ?? ''}
        onChange={(event) => props.onSelectRefundId(event.target.value)}
      >
        {props.refunds.map((row) => (
          <NativeSelectOption key={row.refund_id} value={row.refund_id}>
            {row.refund_id} · {row.request_usd} USD ·{' '}
            {manualRefundStatusLabel(t, row.status)}
            {row.reconcile_orphan_id && row.reconcile_orphan_id > 0
              ? ` · ${t('Reconcile orphan #{{id}}', { id: row.reconcile_orphan_id })}`
              : ''}
            {row.shortfall_quota
              ? ` · ${t('shortfall')} ${row.shortfall_usd}`
              : ''}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {selected && (
        <p className='text-muted-foreground text-sm'>
          {t('Internal reclaim')}:{' '}
          {selected.reclaimed_at ? t('recorded') : t('pending')}.{' '}
          {t('Offline payout')}:{' '}
          {manualRefundPayoutStatusLabel(t, selected.payout_status)}.{' '}
          {selectedHasReconcileOrphan && (
            <>
              {t(
                'Reconcile orphan #{{id}} (no second offline payout required)',
                { id: selected.reconcile_orphan_id }
              )}
              .{' '}
            </>
          )}
          {t('Gift')}: {selected.bonus_at ? t('recorded') : t('pending')}.{' '}
          {t('Commission')}:{' '}
          {selected.commission_at ? t('recorded') : t('pending')}.
        </p>
      )}
      {selected?.status === 'terminated' && (
        <Alert>
          <AlertDescription>
            {props.terminationResult}
            {selected.terminate_note
              ? ` ${t('Note')}: ${selected.terminate_note}`
              : ''}
          </AlertDescription>
        </Alert>
      )}
      {selected &&
        selected.status !== 'completed' &&
        selected.status !== 'terminated' && (
          <div className='space-y-2'>
            <div className='flex flex-wrap gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={!canStep(!selected.approved_at)}
                onClick={() => props.onRunStep('approve')}
              >
                {t('Approve')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={
                  !canStep(Boolean(selected.approved_at) && !selected.reclaimed_at)
                }
                onClick={() => props.onRunStep('reclaim')}
              >
                {t('Record internal reclaim')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={
                  !canStep(Boolean(selected.approved_at) && !selected.bonus_at)
                }
                onClick={() => props.onRunStep('bonus')}
              >
                {t('Record gift reclaim')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={
                  !canStep(
                    Boolean(selected.approved_at) && !selected.commission_at
                  )
                }
                onClick={() => props.onRunStep('commission')}
              >
                {t('Record commission handling')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={
                  !canStep(
                    Boolean(selected.approved_at) &&
                      Boolean(selected.reclaimed_at) &&
                      Boolean(selected.bonus_at) &&
                      Boolean(selected.commission_at) &&
                      payoutReadyForComplete
                  )
                }
                onClick={() => props.onRunStep('complete')}
              >
                {t('Complete refund')}
              </Button>
              <Button
                type='button'
                variant='destructive'
                disabled={!canStep(canTerminate)}
                onClick={() => props.onTerminateOpenChange(true)}
              >
                {t('Terminate refund')}
              </Button>
            </div>
            {isUnknownPayout && (
              <Alert>
                <AlertDescription>
                  {t(
                    'An unknown offline payout cannot be terminated before failure is confirmed'
                  )}
                </AlertDescription>
              </Alert>
            )}
          </div>
        )}
      <ConfirmDialog
        open={props.terminateOpen}
        onOpenChange={props.onTerminateOpenChange}
        title={t('Terminate refund')}
        desc={props.terminationDescription}
        confirmText={t('Terminate refund')}
        destructive
        handleConfirm={() => {
          // Close first so the verification dialog opens over the refund dialog.
          props.onTerminateOpenChange(false)
          props.onRunStep('terminate')
        }}
      >
        <div className='space-y-2'>
          <Label htmlFor='refund-terminate-note'>{t('Note (optional)')}</Label>
          <Textarea
            id='refund-terminate-note'
            value={props.terminateNote}
            onChange={(event) => props.onTerminateNoteChange(event.target.value)}
            rows={3}
          />
        </div>
      </ConfirmDialog>
      {selected &&
        selected.status !== 'completed' &&
        selected.status !== 'terminated' &&
        Boolean(selected.approved_at) && (
          <div className='space-y-2'>
            <Label htmlFor='payout-currency'>
              {t('Offline payout currency')}
            </Label>
            <Input
              id='payout-currency'
              value={props.payoutCurrency}
              onChange={(event) =>
                props.onPayoutCurrencyChange(event.target.value)
              }
            />
            <Label htmlFor='payout-amount'>{t('Offline payout amount')}</Label>
            <Input
              id='payout-amount'
              value={props.payoutAmount}
              inputMode='decimal'
              onChange={(event) =>
                props.onPayoutAmountChange(event.target.value)
              }
            />
            <Label htmlFor='payout-at'>{t('Offline payout time')}</Label>
            <Input
              id='payout-at'
              type='datetime-local'
              value={props.payoutAt}
              onChange={(event) => props.onPayoutAtChange(event.target.value)}
            />
            <Label htmlFor='payout-voucher'>
              {t('Offline payout voucher')}
            </Label>
            <Input
              id='payout-voucher'
              value={props.payoutVoucher}
              onChange={(event) =>
                props.onPayoutVoucherChange(event.target.value)
              }
            />
            <Label htmlFor='payout-status'>{t('Offline payout status')}</Label>
            <NativeSelect
              id='payout-status'
              className='w-full'
              value={props.payoutStatus}
              onChange={(event) =>
                props.onPayoutStatusChange(event.target.value)
              }
            >
              <NativeSelectOption value='success'>
                {t('Success')}
              </NativeSelectOption>
              <NativeSelectOption value='unknown'>
                {t('Unknown')}
              </NativeSelectOption>
              <NativeSelectOption value='failed'>
                {t('Failed')}
              </NativeSelectOption>
            </NativeSelect>
            {(props.needsPayoutRetryKey || props.payoutConflict) && (
              <Alert>
                <AlertDescription className='flex flex-wrap items-center justify-between gap-2'>
                  <span>
                    {t(
                      'Previous payout failed or status is unknown. A new retry key will be used to resubmit the payout result.'
                    )}
                  </span>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    onClick={props.onRegeneratePayoutKey}
                  >
                    {t('Generate new retry key')}
                  </Button>
                </AlertDescription>
              </Alert>
            )}
            <Button
              type='button'
              variant='outline'
              disabled={!canStep(Boolean(selected.approved_at))}
              onClick={() => props.onRunStep('payout')}
            >
              {t('Record offline payout')}
            </Button>
          </div>
        )}
    </div>
  )
}
