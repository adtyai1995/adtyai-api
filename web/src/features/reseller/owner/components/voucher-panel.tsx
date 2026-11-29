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
import { keepPreviousData, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import {
  adtyVoucherKeys,
  cancelOwnerVoucherById,
  freezeOwnerVoucherById,
  getOwnerVouchersList,
  issueOwnerVoucherBatch,
} from '@/features/vouchers/api'
import { VoucherBatchFields } from '@/features/vouchers/components/voucher-batch-fields'
import { VoucherListSection } from '@/features/vouchers/components/voucher-list-section'
import { VoucherReconcileBanner } from '@/features/vouchers/components/voucher-reconcile-banner'
import { VOUCHER_MAX_AMOUNT_USD } from '@/features/vouchers/export'
import { useVoucherBatchController } from '@/features/vouchers/hooks/use-voucher-batch-controller'
import { VoucherBatchResultDialog } from '@/features/vouchers/voucher-batch-result-dialog'
import { useAuthQuery } from '@/hooks/use-auth-query'

import { getOwnerWallets, siteOwnerKeys } from '../api'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import {
  computeOwnerFundingPreview,
  formatFundingUsd,
} from '../lib/funding-preview'

const PAGE_SIZE = 20

/**
 * Subsite owner customer redemption codes (`purpose = 'site_customer'`).
 * Funded automatically from available earnings first and excess margin above
 * the level deposit floor second. Every write asks the owner to verify first.
 */
export function VoucherPanel(props: { siteId: number; closing?: boolean }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const closing = Boolean(props.closing)
  const batch = useVoucherBatchController()

  const [statusFilter, setStatusFilter] = useState('')
  const [batchNoFilter, setBatchNoFilter] = useState('')
  const [page, setPage] = useState(1)

  const list = useAuthQuery({
    queryKey: adtyVoucherKeys.ownerList({
      siteId: props.siteId,
      status: statusFilter,
      batch_no: batchNoFilter.trim(),
      page,
    }),
    queryFn: () =>
      getOwnerVouchersList({
        status: statusFilter,
        batch_no: batchNoFilter.trim(),
        page,
        page_size: PAGE_SIZE,
      }),
    placeholderData: keepPreviousData,
  })

  const wallets = useAuthQuery({
    queryKey: siteOwnerKeys.list('wallets', {}),
    queryFn: getOwnerWallets,
  })

  const walletRows = Array.isArray(wallets.data) ? wallets.data : []
  const unitPreview = computeOwnerFundingPreview(walletRows, batch.amount)
  const effectiveBatchCount = batch.summary.validCount ? batch.summary.count : 1
  const batchMaxAmount =
    Math.max(1, effectiveBatchCount) * VOUCHER_MAX_AMOUNT_USD
  const previewAmount = batch.summary.valid
    ? batch.summary.totalAmountUsd
    : batch.amount
  const preview = computeOwnerFundingPreview(
    walletRows,
    previewAmount,
    unitPreview.exceedsMax ? VOUCHER_MAX_AMOUNT_USD : batchMaxAmount
  )

  const invalidateVoucherQueries = () => {
    void queryClient.invalidateQueries({ queryKey: adtyVoucherKeys.all })
    void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
  }

  const issue = useVerifiedOwnerMutation<
    {
      amount: string
      count: number
      reason: string
      intentKey: string
    },
    { replayed: boolean; count: number }
  >({
    action: 'voucher.issue',
    target: () => props.siteId,
    request: (vars) => ({
      purpose: 'site_customer',
      amount_usd: vars.amount,
      count: vars.count,
      reason: vars.reason,
      intent_key: vars.intentKey,
    }),
    run: async (vars, proof) => {
      const issued = await issueOwnerVoucherBatch(
        {
          purpose: 'site_customer',
          amount_usd: vars.amount,
          count: vars.count,
          reason: vars.reason,
          intent_key: vars.intentKey,
        },
        proof
      )
      const outcome = batch.handleBatchIssued(issued, {
        fallbackReason: vars.reason,
        requestedCount: vars.count,
      })
      invalidateVoucherQueries()
      if (outcome.kind === 'replayed') {
        return { replayed: true, count: outcome.count }
      }
      return { replayed: false, count: outcome.batch.count }
    },
    successMessage: (result) => (result?.replayed ? null : t('Code issued')),
  })

  const freeze = useVerifiedOwnerMutation<number>({
    action: 'voucher.freeze',
    target: (id) => id,
    run: async (id, proof) => {
      await freezeOwnerVoucherById(id, proof)
      invalidateVoucherQueries()
    },
    successMessage: t('Code frozen'),
  })

  const cancel = useVerifiedOwnerMutation<number>({
    action: 'voucher.cancel',
    target: (id) => id,
    run: async (id, proof) => {
      await cancelOwnerVoucherById(id, proof)
      invalidateVoucherQueries()
    },
    successMessage: t('Code cancelled'),
  })

  const cancelAndReplace = useVerifiedOwnerMutation<number>({
    action: 'voucher.cancel',
    target: (id) => id,
    run: async (id, proof) => {
      await cancelOwnerVoucherById(id, proof)
      invalidateVoucherQueries()
    },
    successMessage: t('Code cancelled'),
    onSuccess: () => {
      batch.prepareReplacement()
    },
  })

  return (
    <div className='flex flex-col gap-8'>
      <SettingsSection
        title={t('Customer redemption codes')}
        description={t(
          'Codes issued here are only for your site customers to redeem in Wallet. Funds are automatically frozen from available earnings first and excess margin above the level floor second. Generate 1 to 100 codes per batch; plaintext codes are shown once.'
        )}
      >
        <form
          className='flex max-w-2xl flex-col gap-3.5'
          onSubmit={(event) => {
            event.preventDefault()
            if (
              closing ||
              issue.isPending ||
              batch.reconciled !== null ||
              !batch.summary.valid ||
              !preview.valid ||
              (wallets.isSuccess && !preview.sufficient) ||
              batch.reason.trim() === ''
            ) {
              return
            }
            const trimmedAmount = batch.amount.trim()
            const trimmedReason = batch.reason.trim()
            const intentKey = batch.resolveIntentKey(
              `site_customer:${trimmedAmount}:${batch.summary.count}:${trimmedReason}`
            )
            issue.mutate({
              amount: trimmedAmount,
              count: batch.summary.count,
              reason: trimmedReason,
              intentKey,
            })
          }}
        >
          <VoucherBatchFields
            idPrefix='voucher'
            layout='grid'
            surface='bordered'
            amount={batch.amount}
            count={batch.countRaw}
            reason={batch.reason}
            summary={batch.summary}
            amountPlaceholder='10.00'
            reasonPlaceholder={t('e.g. Customer campaign / offline top-up')}
            disabled={closing}
            onAmountChange={batch.setAmount}
            onCountChange={batch.setCountRaw}
            onReasonChange={batch.setReason}
            afterSummarySlot={
              <div className='bg-muted/40 border-border space-y-1 rounded-md border p-3 text-xs'>
                <p className='text-muted-foreground'>
                  {t(
                    'Available earnings: ${{earnings}} · Usable excess margin (above ${{floor}} level floor): ${{margin}}',
                    {
                      earnings: formatFundingUsd(preview.earningsAvailable),
                      floor: formatFundingUsd(preview.marginFloor),
                      margin: formatFundingUsd(preview.marginExcessAvailable),
                    }
                  )}
                </p>
                {(unitPreview.exceedsMax || preview.exceedsMax) && (
                  <p className='text-destructive font-medium'>
                    {t('Amount exceeds the maximum limit of 100,000 USD.')}
                  </p>
                )}
                {!unitPreview.exceedsMax && preview.valid && (
                  <p className='font-medium tabular-nums'>
                    {t(
                      'Funding split: Earnings ${{earnings}} + Excess margin ${{margin}}',
                      {
                        earnings: formatFundingUsd(preview.fromEarnings),
                        margin: formatFundingUsd(preview.fromMargin),
                      }
                    )}
                  </p>
                )}
                {!unitPreview.exceedsMax &&
                  preview.valid &&
                  !preview.sufficient && (
                    <p className='text-destructive font-medium tabular-nums'>
                      {t(
                        'Shortfall: ${{shortfall}} USD (deposit floor is reserved)',
                        {
                          shortfall: formatFundingUsd(preview.shortfall),
                        }
                      )}
                    </p>
                  )}
              </div>
            }
          />

          <div className='flex flex-wrap items-center gap-2'>
            <Button
              variant='brand'
              type='submit'
              disabled={
                closing ||
                issue.isPending ||
                batch.reconciled !== null ||
                !batch.summary.valid ||
                !preview.valid ||
                (wallets.isSuccess && !preview.sufficient) ||
                batch.reason.trim() === ''
              }
            >
              {batch.summary.count > 1
                ? t('Issue {{count}} codes', { count: batch.summary.count })
                : t('Issue code')}
            </Button>
            {batch.batchResult && (
              <Button
                type='button'
                variant='outline'
                onClick={() => batch.setResultOpen(true)}
              >
                {t('View last generated codes')}
              </Button>
            )}
          </div>

          {batch.reconciled && (
            <VoucherReconcileBanner
              reconciled={batch.reconciled}
              testId='owner-voucher-reconcile-banner'
              surface='bordered'
              cancelPending={cancelAndReplace.isPending}
              disableCancel={closing}
              onCancelSingle={(id) => {
                if (!closing) cancelAndReplace.mutate(id)
              }}
              onPrepareReplacement={batch.prepareReplacement}
              onFilterBatch={(batchNo) => {
                setBatchNoFilter(batchNo)
                setPage(1)
              }}
            />
          )}
        </form>
      </SettingsSection>

      <VoucherListSection
        title={t('Issued codes')}
        description={t(
          'Manage issued customer redemption codes and funding status.'
        )}
        rows={list.data?.items ?? []}
        total={Number(list.data?.total) || 0}
        page={page}
        pageSize={PAGE_SIZE}
        isPending={list.isPending}
        isFetching={list.isFetching}
        isError={list.isError}
        busy={closing || freeze.isPending || cancel.isPending}
        batchNoFilter={batchNoFilter}
        statusFilter={statusFilter}
        showSource
        onBatchNoFilterChange={setBatchNoFilter}
        onStatusFilterChange={setStatusFilter}
        onPageChange={setPage}
        onRefetch={() => void list.refetch()}
        onFreeze={(voucher) => {
          if (!closing) freeze.mutate(voucher.id)
        }}
        onCancel={(voucher) => {
          if (!closing) cancel.mutate(voucher.id)
        }}
      />

      <VoucherBatchResultDialog
        batch={batch.batchResult}
        open={batch.resultOpen}
        onOpenChange={batch.setResultOpen}
      />
    </div>
  )
}
