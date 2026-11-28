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
import { useMutation, useQuery } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { handleServerError } from '@/lib/handle-server-error'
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
  const [idempotencyKey, setIdempotencyKey] = useState('')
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

  const typedAmount = refundUsd.trim()
  const typedReady = /^\d+(\.\d{1,8})?$/.test(typedAmount)
  const parsedReconcileOrphanId =
    !props.ownerMode && /^\d+$/.test(reconcileOrphanId)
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
    setIdempotencyKey(crypto.randomUUID())
  }, [props.order])

  const exceptionsQuery = useQuery({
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

  const preview = useQuery({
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
  const listing = useQuery({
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
    setPayoutConflict(false)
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
      const proof = await verification.requestVerification({
        scope: props.ownerMode ? 'site.order.refund' : 'adty.topup.refund',
        context: {
          trade_no: props.order?.trade_no,
          reason: reason.trim(),
          refund_usd: typedAmount,
          reconcile_orphan_id: orphanId,
        },
        title: t('Confirm it is you'),
        description: t('Applying a refund requires a fresh verification.'),
      })
      if (!proof?.proof_token) throw new Error('cancelled')
      return refundTopup(
        props.order?.trade_no ?? '',
        reason.trim(),
        idempotencyKey,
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
      setIdempotencyKey(crypto.randomUUID())
      refresh()
    },
    onError: (error) => {
      if (error instanceof Error && error.message === 'cancelled') return
      handleServerError(error)
    },
  })

  const stepMutation = useMutation({
    mutationFn: async (step: ManualRefundStep) => {
      if (!selected) throw new Error('cancelled')
      const { body, context } = buildManualRefundStepPayload({
        tradeNo: props.order?.trade_no,
        refundId: selected.refund_id,
        step,
        payoutIdempotencyKey,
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
        props.order?.trade_no ?? '',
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
      if (step === 'terminate') setTerminateNote('')
      if (step === 'payout') setPayoutConflict(false)
      refresh()
    },
    onError: (error, step) => {
      if (error instanceof Error && error.message === 'cancelled') return
      if (isAxiosError(error) && error.response?.status === 409) {
        if (step === 'payout') setPayoutConflict(true)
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
  const canApply =
    reason.trim() !== '' &&
    typedReady &&
    !applyMutation.isPending &&
    preview.data !== undefined

  return (
    <Dialog
      open={props.order !== null}
      onOpenChange={props.onOpenChange}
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
            onClick={() => props.onOpenChange(false)}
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
      <SecureVerificationDialog {...verification.dialogProps} />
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
          stepPending={stepMutation.isPending}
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
            setPayoutIdempotencyKey(`payout:${crypto.randomUUID()}`)
          }}
        />
      )}
    </Dialog>
  )
}
