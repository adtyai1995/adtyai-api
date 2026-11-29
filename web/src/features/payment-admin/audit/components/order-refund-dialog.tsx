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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { isAxiosError } from 'axios'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { isPositiveDecimalUsd } from '@/lib/money-bigint'
import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  listTopupManualRefunds,
  previewTopupRefund,
  refundTopup,
  runTopupManualRefundStep,
} from '../api'
import { orderTraceSourceLabel } from '../trace-labels'
import {
  buildManualRefundStepPayload,
  fetchAllOrderExceptionTraces,
  isExternalReversalTraceEntry,
  resolveTerminationCopy,
  type ManualRefundStep,
  type OrderActionProps,
} from './order-action-helpers'
import {
  CommissionRefundPreviewDetails,
  RefundFactsSummary,
} from './order-refund-summary'
import { RefundWorkflowPanel } from './order-refund-workflow-panel'

/**
 * Refund: operators apply, approve, record internal reclaim or shortfall,
 * record an offline payout, and complete. External payment is offline only.
 */
export function RefundDialog(
  props: OrderActionProps & { ownerMode?: boolean; ownerSiteId?: number }
) {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [reason, setReason] = useState('')
  const [refundUsd, setRefundUsd] = useState('')
  const [reconcileOrphanId, setReconcileOrphanId] = useState('')
  const [selectedId, setSelectedId] = useState('')
  const [payoutCurrency, setPayoutCurrency] = useState('')
  const [payoutAmount, setPayoutAmount] = useState('')
  const [payoutAt, setPayoutAt] = useState('')
  const [payoutVoucher, setPayoutVoucher] = useState('')
  const [payoutStatus, setPayoutStatus] = useState('success')
  const [payoutIdempotencyKey, setPayoutIdempotencyKey] = useState('')
  const [payoutConflict, setPayoutConflict] = useState(false)
  const [terminateOpen, setTerminateOpen] = useState(false)
  const [terminateNote, setTerminateNote] = useState('')
  const applyIntentRef = useRef<{ signature: string; key: string } | null>(null)
  const stepIntentRef = useRef<
    Record<string, { signature: string; key: string }>
  >({})

  const typedAmount = refundUsd.trim()
  const typedReady = isPositiveDecimalUsd(typedAmount, 8)
  const parsedReconcileOrphanId =
    !props.ownerMode && /^[1-9]\d*$/.test(reconcileOrphanId)
      ? Number(reconcileOrphanId)
      : 0

  useEffect(() => {
    setReason('')
    setRefundUsd('')
    setReconcileOrphanId('')
    setSelectedId('')
    setPayoutCurrency('')
    setPayoutAmount('')
    setPayoutAt('')
    setPayoutVoucher('')
    setPayoutStatus('success')
    setPayoutIdempotencyKey('')
    setPayoutConflict(false)
    setTerminateOpen(false)
    setTerminateNote('')
    applyIntentRef.current = null
    stepIntentRef.current = {}
  }, [props.order])

  const exceptionsQuery = useAuthQuery({
    queryKey: ['topup-refund-orphans', userId, props.order?.trade_no],
    queryFn: () => fetchAllOrderExceptionTraces(props.order?.trade_no ?? ''),
    enabled: props.order !== null && !props.ownerMode,
    retry: false,
    meta: { errorToast: false },
  })
  const pendingReversalOrphans = (exceptionsQuery.data?.items ?? []).filter(
    (entry) =>
      entry.status === 'pending_review' && isExternalReversalTraceEntry(entry)
  )
  const reconcileOrphanParam =
    parsedReconcileOrphanId > 0 ? parsedReconcileOrphanId : undefined
  const hasActivePreview = typedReady || parsedReconcileOrphanId > 0

  const preview = useAuthQuery({
    queryKey: [
      'topup-refund-preview',
      userId,
      props.ownerMode === true,
      props.ownerSiteId,
      props.order?.trade_no,
      typedReady ? typedAmount : '',
      reconcileOrphanParam ?? 0,
    ],
    queryFn: () =>
      previewTopupRefund(
        props.order?.trade_no ?? '',
        typedReady ? typedAmount : undefined,
        props.ownerMode === true,
        reconcileOrphanParam
      ),
    enabled: props.order !== null && hasActivePreview,
  })
  const listing = useAuthQuery({
    queryKey: [
      'topup-manual-refunds',
      userId,
      props.ownerMode === true,
      props.ownerSiteId,
      props.order?.trade_no,
    ],
    queryFn: () =>
      listTopupManualRefunds(
        props.order?.trade_no ?? '',
        props.ownerMode === true
      ),
    enabled: props.order !== null,
  })

  const activePreviewFacts = hasActivePreview ? preview.data?.facts : undefined
  const facts = activePreviewFacts ?? listing.data?.facts
  const occupancy =
    activePreviewFacts?.occupancy ??
    listing.data?.occupancy ??
    facts?.occupancy
  const refunds =
    listing.data?.facts?.manual_refunds ?? facts?.manual_refunds ?? []
  const selected =
    refunds.find((row) => row.refund_id === selectedId) ?? refunds[0]
  const firstRefundId = refunds[0]?.refund_id

  useEffect(() => {
    if (!selectedId && firstRefundId) {
      setSelectedId(firstRefundId)
    }
  }, [firstRefundId, selectedId])

  const selectedRefundId = selected?.refund_id ?? ''
  const selectedPayoutStatus = selected?.payout_status ?? ''
  const needsPayoutRetryKey =
    selectedPayoutStatus === 'failed' || selectedPayoutStatus === 'unknown'

  useEffect(() => {
    setPayoutCurrency('')
    setPayoutAmount('')
    setPayoutAt('')
    setPayoutVoucher('')
    setPayoutStatus('success')
    setPayoutConflict(false)
    setTerminateOpen(false)
    setTerminateNote('')
    stepIntentRef.current = {}
    if (!selectedRefundId) {
      setPayoutIdempotencyKey('')
      return
    }
    setPayoutIdempotencyKey(
      needsPayoutRetryKey
        ? `payout:${crypto.randomUUID()}`
        : `${selectedRefundId}:payout`
    )
  }, [selectedRefundId, needsPayoutRetryKey])

  const refresh = () => {
    void listing.refetch()
    void preview.refetch()
    if (!props.ownerMode) {
      void exceptionsQuery.refetch()
    }
    props.onDone()
  }

  const applyMutation = useMutation({
    mutationFn: async () => {
      const orphanId =
        parsedReconcileOrphanId > 0 ? parsedReconcileOrphanId : undefined
      const tradeNo = props.order?.trade_no ?? ''
      const trimmedReason = reason.trim()
      const signature = JSON.stringify([
        tradeNo,
        typedAmount,
        trimmedReason,
        orphanId ?? 0,
      ])
      if (applyIntentRef.current?.signature !== signature) {
        applyIntentRef.current = {
          signature,
          key: crypto.randomUUID(),
        }
      }
      const key = applyIntentRef.current.key
      const proof = await verification.requestVerification({
        scope: props.ownerMode ? 'site.order.refund' : 'adty.topup.refund',
        context: {
          trade_no: props.order?.trade_no,
          reason: trimmedReason,
          refund_usd: typedAmount,
          reconcile_orphan_id: orphanId,
        },
        title: t('Confirm it is you'),
        description: t('Applying a refund requires a fresh verification.'),
      })
      if (!proof?.proof_token) throw new Error('cancelled')
      return refundTopup(
        tradeNo,
        trimmedReason,
        key,
        0,
        typedAmount,
        proof.proof_token,
        props.ownerMode === true,
        orphanId
      )
    },
    onSuccess: (data) => {
      toast.success(t('Refund application submitted'))
      if (data.refund?.refund_id) setSelectedId(data.refund.refund_id)
      setReconcileOrphanId('')
      applyIntentRef.current = null
      refresh()
    },
    onError: (error) => {
      if (error instanceof Error && error.message === 'cancelled') return
      if (isAxiosError(error) && error.response?.status === 409) {
        applyIntentRef.current = null
      }
      handleServerError(error)
    },
  })

  const stepMutation = useMutation({
    mutationFn: async (step: ManualRefundStep) => {
      if (!selected) throw new Error('cancelled')
      const tradeNo = props.order?.trade_no ?? ''
      let resolvedPayoutKey = payoutIdempotencyKey
      let resolvedStepKey: string | undefined
      if (step === 'payout') {
        const payoutSignature = JSON.stringify([
          tradeNo,
          selected.refund_id,
          payoutStatus,
          payoutCurrency.trim(),
          payoutAmount.trim(),
          payoutVoucher.trim(),
          payoutAt.trim(),
        ])
        const existingPayout = stepIntentRef.current.payout
        if (!existingPayout) {
          resolvedPayoutKey =
            payoutIdempotencyKey || `${selected.refund_id}:payout`
          stepIntentRef.current.payout = {
            signature: payoutSignature,
            key: resolvedPayoutKey,
          }
        } else if (existingPayout.signature !== payoutSignature) {
          resolvedPayoutKey = `payout:${crypto.randomUUID()}`
          stepIntentRef.current.payout = {
            signature: payoutSignature,
            key: resolvedPayoutKey,
          }
          setPayoutIdempotencyKey(resolvedPayoutKey)
        } else {
          resolvedPayoutKey = existingPayout.key
        }
      } else {
        const stepSignature = JSON.stringify([
          tradeNo,
          selected.refund_id,
          step,
          step === 'terminate' ? terminateNote.trim() : '',
        ])
        const existing = stepIntentRef.current[step]
        if (!existing) {
          resolvedStepKey = `${selected.refund_id}:${step}`
          stepIntentRef.current[step] = {
            signature: stepSignature,
            key: resolvedStepKey,
          }
        } else if (existing.signature !== stepSignature) {
          resolvedStepKey = `${selected.refund_id}:${step}:${crypto.randomUUID()}`
          stepIntentRef.current[step] = {
            signature: stepSignature,
            key: resolvedStepKey,
          }
        } else {
          resolvedStepKey = existing.key
        }
      }
      const { body, context } = buildManualRefundStepPayload({
        tradeNo: props.order?.trade_no,
        refundId: selected.refund_id,
        step,
        stepIdempotencyKey: resolvedStepKey,
        payoutIdempotencyKey: resolvedPayoutKey,
        payoutStatus,
        payoutCurrency,
        payoutAmount,
        payoutVoucher,
        payoutAt,
        terminateNote,
      })
      const proof = await verification.requestVerification({
        scope: props.ownerMode
          ? 'site.order.refund_step'
          : 'adty.topup.manual_refund_step',
        context,
        title: t('Confirm it is you'),
        description: t('This refund step requires a fresh verification.'),
      })
      if (!proof?.proof_token) throw new Error('cancelled')
      return runTopupManualRefundStep(
        tradeNo,
        selected.refund_id,
        step,
        body,
        proof.proof_token,
        props.ownerMode === true
      )
    },
    onSuccess: (_data, step) => {
      const done: Partial<Record<typeof step, string>> = {
        complete: t('Refund completed'),
        terminate: t('Refund terminated'),
      }
      toast.success(done[step] ?? t('Refund step recorded'))
      delete stepIntentRef.current[step]
      if (step === 'terminate') setTerminateNote('')
      if (step === 'payout') setPayoutConflict(false)
      refresh()
    },
    onError: (error, step) => {
      if (error instanceof Error && error.message === 'cancelled') return
      if (isAxiosError(error) && error.response?.status === 409) {
        delete stepIntentRef.current[step]
        if (step === 'payout') {
          setPayoutConflict(true)
          setPayoutIdempotencyKey(`payout:${crypto.randomUUID()}`)
        } else if (selected) {
          stepIntentRef.current[step] = {
            signature: '',
            key: `${selected.refund_id}:${step}:${crypto.randomUUID()}`,
          }
        }
        toast.error(
          t(
            'Idempotency key conflict: parameters differ from the previous request. Generate a new retry key or refresh and try again.'
          )
        )
        return
      }
      handleServerError(error)
    },
  })

  const { terminationDescription, terminationResult } = resolveTerminationCopy({
    ownerMode: props.ownerMode,
    order: props.order,
    facts,
    selected,
    t,
  })
  const isBusy =
    applyMutation.isPending || stepMutation.isPending || verification.isActive
  const canApply =
    reason.trim() !== '' &&
    typedReady &&
    !isBusy &&
    preview.data !== undefined &&
    !preview.isError

  return (
    <>
      <Dialog
        open={props.order !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (isBusy) return
          props.onOpenChange(open)
        }}
        title={t('Manual refund')}
        description={t(
          'Apply a USD refund against the original top-up, then approve, record internal principal reclaim or the manual-handling shortfall, record the offline payout, and complete. Do not call the original payment channel.'
        )}
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={isBusy}
              onClick={() => {
                if (isBusy) return
                props.onOpenChange(false)
              }}
            >
              {t('Close')}
            </Button>
            <Button
              type='button'
              variant='destructive'
              onClick={() => applyMutation.mutate()}
              disabled={!canApply}
            >
              {t('Apply refund')}
            </Button>
          </>
        }
      >
        {listing.isError && (
          <ErrorState
            className='min-h-32 py-4'
            description={getServerErrorMessage(listing.error)}
            onRetry={() => void listing.refetch()}
          />
        )}
        {facts && (
          <RefundFactsSummary
            facts={facts}
            occupancy={occupancy}
            fallbackUsername={props.order?.username}
          />
        )}
        <div className='space-y-1'>
          <Label htmlFor='refund-usd'>{t('Refund amount in USD')}</Label>
          <Input
            id='refund-usd'
            value={refundUsd}
            inputMode='decimal'
            autoComplete='off'
            onChange={(event) => setRefundUsd(event.target.value)}
          />
        </div>
        {hasActivePreview && preview.isError && (
          <ErrorState
            className='min-h-32 py-4'
            description={getServerErrorMessage(preview.error)}
            onRetry={() => void preview.refetch()}
          />
        )}
        {hasActivePreview && preview.data && (
          <CommissionRefundPreviewDetails
            preview={preview.data}
            siteId={facts?.site_id ?? props.order?.site_id ?? 0}
          />
        )}
        {!props.ownerMode && pendingReversalOrphans.length > 0 && (
          <div className='space-y-2'>
            <Label htmlFor='refund-reconcile-orphan'>
              {t('Reconcile external reversal event (optional)')}
            </Label>
            <NativeSelect
              id='refund-reconcile-orphan'
              className='w-full'
              value={reconcileOrphanId}
              onChange={(event) => setReconcileOrphanId(event.target.value)}
            >
              <NativeSelectOption value=''>
                {t('None (standard offline refund)')}
              </NativeSelectOption>
              {pendingReversalOrphans.map((entry) => (
                <NativeSelectOption key={entry.id} value={String(entry.id)}>
                  #{entry.id} ·{' '}
                  {orderTraceSourceLabel(t, entry.source || entry.kind)} ·{' '}
                  {entry.reference}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            {parsedReconcileOrphanId > 0 && (
              <Alert>
                <AlertDescription>
                  {t(
                    'This refund will reconcile the selected external reversal event. No second offline payout is required.'
                  )}
                </AlertDescription>
              </Alert>
            )}
          </div>
        )}
        <div className='space-y-2'>
          <Label htmlFor='refund-reason'>{t('Reason (required)')}</Label>
          <Textarea
            id='refund-reason'
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            rows={3}
          />
        </div>
        {refunds.length > 0 && (
          <RefundWorkflowPanel
            refunds={refunds}
            selected={selected}
            onSelectRefundId={setSelectedId}
            terminationDescription={terminationDescription}
            terminationResult={terminationResult}
            stepPending={isBusy}
            onRunStep={(step) => stepMutation.mutate(step)}
            terminateOpen={terminateOpen}
            onTerminateOpenChange={setTerminateOpen}
            terminateNote={terminateNote}
            onTerminateNoteChange={setTerminateNote}
            payoutCurrency={payoutCurrency}
            onPayoutCurrencyChange={setPayoutCurrency}
            payoutAmount={payoutAmount}
            onPayoutAmountChange={setPayoutAmount}
            payoutAt={payoutAt}
            onPayoutAtChange={setPayoutAt}
            payoutVoucher={payoutVoucher}
            onPayoutVoucherChange={setPayoutVoucher}
            payoutStatus={payoutStatus}
            onPayoutStatusChange={setPayoutStatus}
            needsPayoutRetryKey={needsPayoutRetryKey}
            payoutConflict={payoutConflict}
            onRegeneratePayoutKey={() => {
              setPayoutConflict(false)
              delete stepIntentRef.current.payout
              setPayoutIdempotencyKey(`payout:${crypto.randomUUID()}`)
            }}
          />
        )}
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
