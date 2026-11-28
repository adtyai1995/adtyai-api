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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { SITE_ADMIN_ROOT_KEY } from '@/features/adty-site-shared/query-keys'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { handleServerError } from '@/lib/handle-server-error'

import {
  adtyVoucherKeys,
  cancelAdminVoucherById,
  createVoucherBatchIntentKey,
  issueAdminVoucherBatch,
  type VoucherBatchIssued,
} from './api'
import { VoucherBatchFields } from './components/voucher-batch-fields'
import { VoucherReconcileBanner } from './components/voucher-reconcile-banner'
import {
  computeVoucherBatchTotal,
  normalizeVoucherBatchResult,
  type NormalizedVoucherBatch,
} from './export'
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

  const [amount, setAmount] = useState('')
  const [countRaw, setCountRaw] = useState('1')
  const [reason, setReason] = useState('')
  const intentRef = useRef<{ signature: string; key: string } | null>(null)
  const [reconciled, setReconciled] = useState<VoucherBatchIssued | null>(null)
  const [batchResult, setBatchResult] = useState<NormalizedVoucherBatch | null>(
    null
  )
  const [resultOpen, setResultOpen] = useState(false)

  useEffect(() => {
    setAmount('')
    setCountRaw('1')
    setReason('')
    setReconciled(null)
    intentRef.current = null
  }, [props.siteId])

  useEffect(() => {
    if (!props.open) {
      setAmount('')
      setCountRaw('1')
      setReason('')
      setReconciled(null)
      intentRef.current = null
    }
  }, [props.open])

  const batchSummary = computeVoucherBatchTotal(amount, countRaw)

  const refresh = () => {
    void client.invalidateQueries({ queryKey: adtyVoucherKeys.all })
    void client.invalidateQueries({ queryKey: SITE_ADMIN_ROOT_KEY })
    void invalidateSidebarBadges(client)
  }

  const issue = useMutation({
    mutationFn: (input: {
      siteId: number
      amountUsd: string
      count: number
      reason: string
      intentKey: string
      targetSiteLabel: string
    }) =>
      issueAdminVoucherBatch({
        purpose: 'site_margin',
        site_id: input.siteId,
        amount_usd: input.amountUsd,
        count: input.count,
        reason: input.reason,
        intent_key: input.intentKey,
      }),
    onSuccess: (issued, input) => {
      const normalized = normalizeVoucherBatchResult(issued, {
        fallbackReason: input.reason,
        targetSiteLabel: input.targetSiteLabel,
      })
      if (issued.replayed || !normalized) {
        setReconciled(issued)
        refresh()
        return
      }
      intentRef.current = null
      setReconciled(null)
      setAmount('')
      setCountRaw('1')
      setReason('')
      props.onOpenChange(false)
      setBatchResult(normalized)
      setResultOpen(true)
      toast.success(
        t('Issued {{count}} margin recharge code(s)', {
          count: normalized.count,
        })
      )
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const cancelReconciled = useMutation({
    mutationFn: (id: number) => cancelAdminVoucherById(id),
    onSuccess: () => {
      intentRef.current = null
      setReconciled(null)
      toast.success(t('Code cancelled'))
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const handleSubmit = () => {
    const trimmedAmount = amount.trim()
    const trimmedReason = reason.trim()
    if (
      issue.isPending ||
      reconciled !== null ||
      !batchSummary.valid ||
      trimmedReason === ''
    ) {
      return
    }
    const signature = `site_margin:${props.siteId}:${trimmedAmount}:${batchSummary.count}:${trimmedReason}`
    if (intentRef.current?.signature !== signature) {
      intentRef.current = {
        signature,
        key: createVoucherBatchIntentKey(),
      }
    }
    issue.mutate({
      siteId: props.siteId,
      amountUsd: trimmedAmount,
      count: batchSummary.count,
      reason: trimmedReason,
      intentKey: intentRef.current.key,
      targetSiteLabel: `${props.siteLabel} (${props.ownerLabel})`,
    })
  }

  return (
    <>
      <Dialog
        open={props.open}
        onOpenChange={(nextOpen) => {
          if (!issue.isPending) props.onOpenChange(nextOpen)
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
              disabled={issue.isPending}
              onClick={() => props.onOpenChange(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              variant='brand'
              disabled={
                issue.isPending ||
                reconciled !== null ||
                !batchSummary.valid ||
                reason.trim() === ''
              }
              onClick={handleSubmit}
            >
              {batchSummary.count > 1
                ? t('Issue {{count}} margin codes', {
                    count: batchSummary.count,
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
            amount={amount}
            count={countRaw}
            reason={reason}
            summary={batchSummary}
            amountPlaceholder='100.00'
            reasonPlaceholder={t('e.g. Offline bank transfer margin deposit')}
            layout='grid'
            surface='bordered'
            onAmountChange={(value) => {
              setAmount(value)
              setReconciled(null)
            }}
            onCountChange={(value) => {
              setCountRaw(value)
              setReconciled(null)
            }}
            onReasonChange={(value) => {
              setReason(value)
              setReconciled(null)
            }}
          />

          {reconciled && (
            <VoucherReconcileBanner
              reconciled={reconciled}
              testId='quick-margin-reconcile-banner'
              surface='bordered'
              cancelPending={cancelReconciled.isPending}
              onCancelSingle={(id) => cancelReconciled.mutate(id)}
              onPrepareReplacement={() => {
                intentRef.current = null
                setReconciled(null)
              }}
            />
          )}
        </div>
      </Dialog>

      <VoucherBatchResultDialog
        batch={batchResult}
        open={resultOpen}
        onOpenChange={setResultOpen}
      />
    </>
  )
}
