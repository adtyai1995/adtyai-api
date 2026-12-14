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
import { useMutation } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { DraftDiscardDialog } from '@/components/settings/draft-discard-dialog'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  resolvePaymentOrphan,
  type PaymentOrphanDismissalReason,
  type PaymentOrphanEvent,
  type PaymentOrphanReviewRequest,
} from '../api'
import { orphanStatusLabel } from '../trace-labels'

const outcomes = {
  pending_review: 'Pending review',
  never_credited: 'Never credited',
  dismissed: 'Dismiss',
} as const

const dismissalReasons = {
  not_this_order: 'This reversal belongs to another order',
  reversal_canceled: 'The provider canceled this reversal',
} as const

/** Records provider evidence for a payment review. */
export function PaymentOrphanReviewDialog(props: {
  event: PaymentOrphanEvent
  canReview: boolean
  onClose: () => void
  onDone: () => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const review = props.event.review
  const initial = {
    status: 'pending_review' as PaymentOrphanReviewRequest['status'],
    amount: review?.external_amount ?? '0',
    currency: review?.external_currency ?? '',
    proof: review?.proof ?? '',
    note: review?.note ?? '',
    dismissal: '' as PaymentOrphanDismissalReason | '',
  }
  const [draft, setDraft] = useState(initial)
  const [discardOpen, setDiscardOpen] = useState(false)
  const editable = props.canReview && props.event.status === 'pending_review'
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const canReconcile =
    isRoot &&
    props.canReview &&
    review &&
    review.status === props.event.status &&
    (review.status === 'pending_review' || review.status === 'refunded') &&
    review.trade_no === props.event.reference_id &&
    /[1-9]/.test(review.external_amount) &&
    !!review.proof.trim() &&
    !!review.external_currency.trim()
  const dirty = Object.keys(initial).some(
    (key) =>
      draft[key as keyof typeof draft] !== initial[key as keyof typeof initial]
  )
  const verification = useSecureVerification()
  const mutation = useMutation({
    mutationFn: async (request: PaymentOrphanReviewRequest) => {
      const proof = await verification.requestVerification({
        scope: 'adty.payment_orphan.resolve',
        context: { id: props.event.id, ...request },
        title: t('Confirm it is you'),
        description:
          request.status === 'refunded'
            ? t(
                'Confirm the cumulative reversal of {{amount}} {{currency}} for order {{order}}.',
                {
                  amount: request.external_amount,
                  currency: request.external_currency,
                  order: request.trade_no,
                }
              )
            : t('Saving a payment review requires a fresh verification.'),
      })
      if (!proof?.proof_token) return false
      await resolvePaymentOrphan(props.event.id, request, proof.proof_token)
      return true
    },
    onSuccess: (done) => {
      if (!done) return
      toast.success(t('Review saved'))
      props.onDone()
      props.onClose()
    },
    onError: (error) => handleServerError(error),
  })
  const close = () => {
    if (mutation.isPending || verification.isActive) return
    if (editable && dirty) setDiscardOpen(true)
    else props.onClose()
  }
  const amount = draft.amount.trim()
  const decimal = /^[0-9]{1,12}(?:\.[0-9]{1,8})?$/.test(amount)
  const positive = decimal && /[1-9]/.test(amount)
  const dismissed = draft.status === 'dismissed'
  const validAmount = decimal && (draft.status === 'pending_review' || positive)
  const proofTooLong = new TextEncoder().encode(draft.proof.trim()).length > 512
  const noteTooLong = new TextEncoder().encode(draft.note.trim()).length > 2000
  const ready =
    editable &&
    props.event.reference_id.trim() !== '' &&
    draft.proof.trim() !== '' &&
    !proofTooLong &&
    draft.note.trim() !== '' &&
    !noteTooLong &&
    (dismissed
      ? draft.dismissal !== ''
      : validAmount &&
        /^[A-Z]{3,16}$/.test(draft.currency.trim().toUpperCase()))
  const save = () => {
    if (!ready || mutation.isPending || verification.isActive) return
    mutation.mutate({
      status: draft.status,
      trade_no: props.event.reference_id,
      external_amount: dismissed ? '0' : amount,
      external_currency: dismissed ? '' : draft.currency.trim().toUpperCase(),
      proof: draft.proof.trim(),
      note: draft.note.trim(),
      ...(dismissed && draft.dismissal
        ? { dismissal_reason: draft.dismissal }
        : {}),
    })
  }
  return (
    <>
      <Dialog
        open={!verification.isActive}
        onOpenChange={(open) => {
          if (!open) close()
        }}
        title={t('Review payment event')}
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={mutation.isPending || verification.isActive}
              onClick={close}
            >
              {t(editable ? 'Cancel' : 'Close')}
            </Button>
            {canReconcile && (
              <Button
                type='button'
                variant='destructive'
                disabled={dirty || verification.isActive || mutation.isPending}
                onClick={() =>
                  mutation.mutate({
                    status: 'refunded',
                    trade_no: review.trade_no,
                    external_amount: review.external_amount,
                    external_currency: review.external_currency,
                    proof: review.proof,
                    note: review.note,
                  })
                }
              >
                {t('Reconcile external reversal')}
              </Button>
            )}
            {editable && (
              <Button
                type='button'
                variant='brand'
                disabled={!ready || mutation.isPending || verification.isActive}
                onClick={save}
              >
                {t('Save review')}
              </Button>
            )}
          </>
        }
      >
        <div className='space-y-2'>
          <Label htmlFor={`${id}-order`}>{t('Order number')}</Label>
          <Input id={`${id}-order`} value={props.event.reference_id} readOnly />
          {!props.event.reference_id.trim() && (
            <p role='note' className='text-muted-foreground text-sm'>
              {t(
                'Wait for this payment event to be linked to its original order before reviewing it.'
              )}
            </p>
          )}
        </div>
        {review ? (
          <section
            aria-label={t('Latest recorded review')}
            className='bg-muted/30 space-y-3 rounded-md border p-3 text-sm'
          >
            <h3 className='font-medium'>{t('Latest recorded review')}</h3>
            <dl className='grid gap-x-4 gap-y-2 sm:grid-cols-2'>
              <dt className='text-muted-foreground'>{t('Review outcome')}</dt>
              <dd>{orphanStatusLabel(t, review.status)}</dd>
              <dt className='text-muted-foreground'>
                {t('Cumulative external reversal amount')}
              </dt>
              <dd>
                {review.external_amount} {review.external_currency}
              </dd>
              <dt className='text-muted-foreground'>
                {t('Proof (transaction hash or platform order number)')}
              </dt>
              <dd className='break-all'>{review.proof}</dd>
              <dt className='text-muted-foreground'>{t('Note')}</dt>
              <dd className='break-words whitespace-pre-wrap'>{review.note}</dd>
              <dt className='text-muted-foreground'>{t('Time')}</dt>
              <dd>{formatTimestamp(review.created_at)}</dd>
              <dt className='text-muted-foreground'>{t('Operator')}</dt>
              <dd className='tabular-nums'>
                {formatUserIdentity(
                  review.operator_id,
                  review.operator_username
                )}
              </dd>
              {review.dismissal_reason && (
                <>
                  <dt className='text-muted-foreground'>
                    {t('Dismissal reason')}
                  </dt>
                  <dd>{t(dismissalReasons[review.dismissal_reason])}</dd>
                </>
              )}
            </dl>
            {canReconcile && (
              <p role='note' className='text-muted-foreground'>
                {t(
                  'Reconciliation applies only the outstanding amount from the recorded evidence. Save any changes to the review first.'
                )}
              </p>
            )}
          </section>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t('No review has been recorded yet.')}
          </p>
        )}
        {editable && (
          <fieldset
            disabled={mutation.isPending || verification.isActive}
            className='space-y-4'
          >
            <div className='space-y-2'>
              <Label htmlFor={`${id}-outcome`}>{t('Review outcome')}</Label>
              <NativeSelect
                id={`${id}-outcome`}
                className='w-full'
                value={draft.status}
                onChange={(event) =>
                  setDraft({
                    ...draft,
                    status: event.target
                      .value as PaymentOrphanReviewRequest['status'],
                  })
                }
              >
                {Object.entries(outcomes).map(([status, label]) => (
                  <NativeSelectOption key={status} value={status}>
                    {t(label)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            {dismissed ? (
              <>
                <p role='note' className='text-destructive text-sm'>
                  {t(
                    'Dismissing this event removes the block on late payment credit.'
                  )}
                </p>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-dismissal`}>
                    {t('Dismissal reason')}
                  </Label>
                  <NativeSelect
                    id={`${id}-dismissal`}
                    className='w-full'
                    value={draft.dismissal}
                    onChange={(event) =>
                      setDraft({
                        ...draft,
                        dismissal: event.target.value as
                          | PaymentOrphanDismissalReason
                          | '',
                      })
                    }
                  >
                    <NativeSelectOption value=''>
                      {t('Select a reason')}
                    </NativeSelectOption>
                    {Object.entries(dismissalReasons).map(([reason, label]) => (
                      <NativeSelectOption key={reason} value={reason}>
                        {t(label)}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </div>
              </>
            ) : (
              <div className='grid gap-4 sm:grid-cols-2'>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-amount`}>
                    {t('Cumulative external reversal amount')}
                  </Label>
                  <Input
                    id={`${id}-amount`}
                    inputMode='decimal'
                    value={draft.amount}
                    aria-invalid={!validAmount}
                    aria-describedby={`${id}-amount-help`}
                    onChange={(event) =>
                      setDraft({ ...draft, amount: event.target.value })
                    }
                  />
                  <p
                    id={`${id}-amount-help`}
                    className='text-muted-foreground text-xs'
                  >
                    {t('Enter up to 12 whole digits and 8 decimal places.')}
                  </p>
                </div>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-currency`}>
                    {t('External reversal currency')}
                  </Label>
                  <Input
                    id={`${id}-currency`}
                    value={draft.currency}
                    maxLength={16}
                    onChange={(event) =>
                      setDraft({ ...draft, currency: event.target.value })
                    }
                  />
                </div>
              </div>
            )}
            <div className='space-y-2'>
              <Label htmlFor={`${id}-proof`}>
                {t('Proof (transaction hash or platform order number)')}
              </Label>
              <Input
                id={`${id}-proof`}
                aria-invalid={proofTooLong || undefined}
                aria-describedby={
                  proofTooLong ? `${id}-proof-error` : undefined
                }
                value={draft.proof}
                onChange={(event) =>
                  setDraft({ ...draft, proof: event.target.value })
                }
              />
              {proofTooLong && (
                <FieldError id={`${id}-proof-error`}>
                  {t('Enter at most {{limit}} UTF-8 bytes', { limit: 512 })}
                </FieldError>
              )}
            </div>
            <div className='space-y-2'>
              <Label htmlFor={`${id}-note`}>{t('Note')}</Label>
              <Textarea
                id={`${id}-note`}
                aria-invalid={noteTooLong || undefined}
                aria-describedby={noteTooLong ? `${id}-note-error` : undefined}
                value={draft.note}
                rows={3}
                onChange={(event) =>
                  setDraft({ ...draft, note: event.target.value })
                }
              />
              {noteTooLong && (
                <FieldError id={`${id}-note-error`}>
                  {t('Enter at most {{limit}} UTF-8 bytes', { limit: 2000 })}
                </FieldError>
              )}
            </div>
          </fieldset>
        )}
      </Dialog>
      <DraftDiscardDialog
        open={discardOpen && !verification.isActive}
        onOpenChange={setDiscardOpen}
        onDiscard={props.onClose}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
