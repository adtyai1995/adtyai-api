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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { SITE_ADMIN_ROOT_KEY } from '@/lib/adty-query-keys'
import { handleServerError } from '@/lib/handle-server-error'

import {
  adtyVoucherKeys,
  cancelAdminVoucherById,
  issueAdminVoucherBatch,
} from './api'
import { VoucherBatchFields } from './components/voucher-batch-fields'
import { VoucherReconcileBanner } from './components/voucher-reconcile-banner'
import { useVoucherBatchController } from './hooks/use-voucher-batch-controller'
import { VoucherBatchResultDialog } from './voucher-batch-result-dialog'

/**
 * Quick-issue modal pre-bound to a single active subsite inside Site Detail ->
 * Level & Wallets (`site-detail-page.tsx`). Supports batch quantity 1–100 and
 * opens `VoucherBatchResultDialog` on success.
 */
export function QuickMarginVoucherDialog(props: {
  siteId: number
  siteLabel: string
  ownerLabel: string
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const batch = useVoucherBatchController({ intentPrefix: 'vch-batch' })
  const { resetForm } = batch

  useEffect(() => {
    resetForm()
  }, [props.siteId, resetForm])

  useEffect(() => {
    if (!props.open) resetForm()
  }, [props.open, resetForm])

  const refresh = () => {
    void client.invalidateQueries({ queryKey: adtyVoucherKeys.all })
    void client.invalidateQueries({ queryKey: SITE_ADMIN_ROOT_KEY })
    void invalidateSidebarBadges(client)
  }

  const issue = useMutation({
    mutationFn: async (input: {
      siteId: number
      amountUsd: string
      count: number
      reason: string
      intentKey: string
      targetSiteLabel: string
    }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: {
          action: 'issue',
          purpose: 'site_margin',
          amount_usd: input.amountUsd,
          count: input.count,
          ...(input.siteId > 0 ? { site_id: input.siteId } : {}),
        },
        title: t('Confirm it is you'),
        description: t(
          'Issuing margin recharge codes requires fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return issueAdminVoucherBatch(
        {
          purpose: 'site_margin',
          site_id: input.siteId,
          amount_usd: input.amountUsd,
          count: input.count,
          reason: input.reason,
          intent_key: input.intentKey,
        },
        proof.proof_token
      )
    },
    onSuccess: (issued, input) => {
      if (!issued) return
      const outcome = batch.handleBatchIssued(issued, {
        fallbackReason: input.reason,
        requestedCount: input.count,
        targetSiteLabel: input.targetSiteLabel,
      })
      if (outcome.kind === 'issued') {
        props.onOpenChange(false)
        toast.success(
          t('Issued {{count}} margin recharge code(s)', {
            count: outcome.batch.count,
          })
        )
      }
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const cancelReconciled = useMutation({
    mutationFn: async (id: number) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: { action: 'cancel', voucher_id: id },
        title: t('Confirm it is you'),
        description: t(
          'Cancelling a margin recharge code requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await cancelAdminVoucherById(id, proof.proof_token)
      return true
    },
    onSuccess: (cancelled) => {
      if (!cancelled) return
      batch.prepareReplacement()
      toast.success(t('Code cancelled'))
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const handleSubmit = () => {
    const trimmedAmount = batch.amount.trim()
    const trimmedReason = batch.reason.trim()
    if (
      issue.isPending ||
      batch.reconciled !== null ||
      !batch.summary.valid ||
      trimmedReason === ''
    ) {
      return
    }
    const intentKey = batch.resolveIntentKey(
      `site_margin:${props.siteId}:${trimmedAmount}:${batch.summary.count}:${trimmedReason}`
    )
    issue.mutate({
      siteId: props.siteId,
      amountUsd: trimmedAmount,
      count: batch.summary.count,
      reason: trimmedReason,
      intentKey,
      targetSiteLabel: `${props.siteLabel} (${props.ownerLabel})`,
    })
  }

  return (
    <>
      <Dialog
        open={props.open && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && verification.isActive) return
          if (!issue.isPending && !cancelReconciled.isPending) {
            props.onOpenChange(nextOpen)
          }
        }}
        title={t('Issue margin recharge code')}
        description={t(
          'Pre-bound to {{site}} ({{owner}}). Only this site owner can redeem these codes into the margin wallet.',
          { site: props.siteLabel, owner: props.ownerLabel }
        )}
        contentClassName='sm:max-w-lg'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={
                issue.isPending ||
                cancelReconciled.isPending ||
                verification.isActive
              }
              onClick={() => props.onOpenChange(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              variant='brand'
              disabled={
                issue.isPending ||
                batch.reconciled !== null ||
                !batch.summary.valid ||
                batch.reason.trim() === ''
              }
              onClick={handleSubmit}
            >
              {batch.summary.count > 1
                ? t('Issue {{count}} margin codes', {
                    count: batch.summary.count,
                  })
                : t('Issue margin recharge code')}
            </Button>
          </>
        }
      >
        <div className='flex flex-col gap-3.5'>
          <div className='bg-muted/40 border-border rounded-lg border px-3 py-2 text-xs'>
            <span className='text-muted-foreground'>{t('Target site')}: </span>
            <span className='font-medium'>
              {props.siteLabel} ({props.ownerLabel})
            </span>
          </div>

          <VoucherBatchFields
            idPrefix='quick-margin'
            amount={batch.amount}
            count={batch.countRaw}
            reason={batch.reason}
            summary={batch.summary}
            amountPlaceholder='100.00'
            reasonPlaceholder={t('e.g. Offline bank transfer margin deposit')}
            layout='grid'
            surface='bordered'
            onAmountChange={batch.setAmount}
            onCountChange={batch.setCountRaw}
            onReasonChange={batch.setReason}
          />

          {batch.reconciled && (
            <VoucherReconcileBanner
              reconciled={batch.reconciled}
              testId='quick-margin-reconcile-banner'
              surface='bordered'
              cancelPending={cancelReconciled.isPending}
              onCancelSingle={(id) => cancelReconciled.mutate(id)}
              onPrepareReplacement={batch.prepareReplacement}
            />
          )}
        </div>
      </Dialog>

      <VoucherBatchResultDialog
        batch={batch.batchResult}
        open={batch.resultOpen && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && verification.isActive) return
          batch.setResultOpen(nextOpen)
        }}
      />

      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
