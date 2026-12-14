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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  completeTopupManually,
  queryTopupPayment,
  type RechargeAuditOrder,
} from '../api'

type OrderActionProps = {
  order: RechargeAuditOrder | null
  onOpenChange: (open: boolean) => void
  onDone: () => void
}

export function QueryPaymentDialog(props: OrderActionProps) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canCredit = canAdmin(user, ADTY_PERMISSIONS.FINANCE_MANUAL_CREDIT)
  const verification = useSecureVerification()
  const mutation = useMutation({
    meta: { errorToast: false },
    mutationFn: async () => {
      if (
        !props.order?.actions.query ||
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.FINANCE_MANUAL_CREDIT
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const tradeNo = props.order.trade_no
      const proof = await verification.requestVerification({
        scope: 'adty.topup.query',
        context: { trade_no: tradeNo },
        title: t('Confirm it is you'),
        description: t(
          'Querying the provider may credit the order, so it requires a fresh verification.'
        ),
      })
      // Cancelling the verification leaves the dialog as it was.
      if (!proof?.proof_token) return null
      return queryTopupPayment(tradeNo, proof.proof_token)
    },
    onSuccess: (data) => {
      if (data) props.onDone()
    },
  })
  const resetQuery = mutation.reset
  useEffect(() => resetQuery(), [props.order?.trade_no, resetQuery])
  if (!canCredit) return null
  const completed = mutation.data?.status === 'success'
  return (
    <>
      <ConfirmDialog
        open={props.order !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (mutation.isPending || verification.isActive) return
          props.onOpenChange(open)
        }}
        title={t('Query payment')}
        desc={t(
          'Query the original payment provider. A confirmed payment is credited using the saved order details.'
        )}
        confirmText={t('Query payment')}
        handleConfirm={() => mutation.mutate()}
        isLoading={mutation.isPending || verification.isActive}
        disabled={completed}
      >
        <code className='text-xs break-all'>{props.order?.trade_no}</code>
        {mutation.isError && (
          <Alert variant='destructive'>
            <AlertDescription>
              {getServerErrorMessage(mutation.error)}
            </AlertDescription>
          </Alert>
        )}
        {mutation.data && (
          <Alert>
            <AlertDescription>
              {completed
                ? t('Order completed')
                : t('No confirmed payment found')}
            </AlertDescription>
          </Alert>
        )}
      </ConfirmDialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}

/** Manual completion after checking the payment at the provider. */
export function ManualCompleteDialog(props: OrderActionProps) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canCredit = canAdmin(user, ADTY_PERMISSIONS.FINANCE_MANUAL_CREDIT)
  const verification = useSecureVerification()
  const [proof, setProof] = useState('')
  const [note, setNote] = useState('')
  useEffect(() => {
    setProof('')
    setNote('')
  }, [props.order])
  const mutation = useMutation({
    mutationFn: async () => {
      if (
        !props.order?.actions.complete ||
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.FINANCE_MANUAL_CREDIT
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const tradeNo = props.order.trade_no
      const evidence = proof.trim()
      const reason = note.trim()
      const verified = await verification.requestVerification({
        scope: 'adty.topup.manual_complete',
        context: { trade_no: tradeNo, proof: evidence, note: reason },
        title: t('Confirm it is you'),
        description: t(
          'Completing an order manually requires a fresh verification.'
        ),
      })
      if (!verified?.proof_token) return false
      await completeTopupManually(
        tradeNo,
        evidence,
        reason,
        verified.proof_token
      )
      return true
    },
    onSuccess: (done) => {
      if (!done) return
      toast.success(t('Order completed'))
      props.onDone()
      props.onOpenChange(false)
    },
    onError: (error) => handleServerError(error),
  })
  if (!canCredit) return null
  const proofTooLong = new TextEncoder().encode(proof.trim()).length > 1024
  const noteTooLong = new TextEncoder().encode(note.trim()).length > 1024
  const ready =
    proof.trim() !== '' && note.trim() !== '' && !proofTooLong && !noteTooLong
  return (
    <>
      <Dialog
        open={props.order !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (mutation.isPending || verification.isActive) return
          props.onOpenChange(open)
        }}
        title={t('Complete order manually')}
        description={t(
          'Check the payment in the provider console first. The order is credited with its face value and bonus.'
        )}
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={mutation.isPending || verification.isActive}
              onClick={() => {
                if (mutation.isPending || verification.isActive) return
                props.onOpenChange(false)
              }}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              onClick={() => mutation.mutate()}
              disabled={!ready || mutation.isPending || verification.isActive}
            >
              {t('Complete')}
            </Button>
          </>
        }
      >
        <div className='space-y-2'>
          <Label htmlFor='manual-proof'>
            {t('Proof (transaction hash or platform order number)')}
          </Label>
          <Input
            id='manual-proof'
            aria-invalid={proofTooLong || undefined}
            aria-describedby={proofTooLong ? 'manual-proof-error' : undefined}
            value={proof}
            onChange={(e) => setProof(e.target.value)}
          />
          {proofTooLong && (
            <FieldError id='manual-proof-error'>
              {t('Enter at most {{limit}} UTF-8 bytes', { limit: 1024 })}
            </FieldError>
          )}
        </div>
        <div className='space-y-2'>
          <Label htmlFor='manual-note'>{t('Note')}</Label>
          <Textarea
            id='manual-note'
            aria-invalid={noteTooLong || undefined}
            aria-describedby={noteTooLong ? 'manual-note-error' : undefined}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            rows={3}
          />
          {noteTooLong && (
            <FieldError id='manual-note-error'>
              {t('Enter at most {{limit}} UTF-8 bytes', { limit: 1024 })}
            </FieldError>
          )}
        </div>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
