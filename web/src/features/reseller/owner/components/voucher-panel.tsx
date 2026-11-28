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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { RefreshCw } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PageSwitcher } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  VOUCHER_STATUSES,
  voucherStatusLabel,
} from '@/features/vouchers/voucher-labels'
import {
  adtyVoucherKeys,
  cancelOwnerVoucherById,
  freezeOwnerVoucherById,
  getOwnerVouchersList,
  issueOwnerVoucherBatch,
  type VoucherBatchIssued,
} from '@/features/vouchers/api'
import { VoucherBatchFields } from '@/features/vouchers/components/voucher-batch-fields'
import { VoucherReconcileBanner } from '@/features/vouchers/components/voucher-reconcile-banner'
import {
  computeVoucherBatchTotal,
  normalizeVoucherBatchResult,
  VOUCHER_MAX_AMOUNT_USD,
  type NormalizedVoucherBatch,
} from '@/features/vouchers/export'
import { VoucherBatchResultDialog } from '@/features/vouchers/voucher-batch-result-dialog'
import { VoucherListTable } from '@/features/vouchers/voucher-list-table'
import { SettingsSection } from '@/components/settings/settings-section'

import { getOwnerWallets, siteOwnerKeys } from '../api'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import {
  computeOwnerFundingPreview,
  formatFundingUsd,
} from '../lib/funding-preview'
import { newIdempotencyKey } from '../lib/site-owner'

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

  const [amount, setAmount] = useState('')
  const [countRaw, setCountRaw] = useState('1')
  const [reason, setReason] = useState('')
  const [batchResult, setBatchResult] = useState<NormalizedVoucherBatch | null>(
    null
  )
  const [resultOpen, setResultOpen] = useState(false)
  const [reconciled, setReconciled] = useState<VoucherBatchIssued | null>(null)

  const [statusFilter, setStatusFilter] = useState('')
  const [batchNoFilter, setBatchNoFilter] = useState('')
  const [page, setPage] = useState(1)
  const intentRef = useRef<{ payload: string; key: string } | null>(null)

  const batchSummary = computeVoucherBatchTotal(amount, countRaw)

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
  const unitPreview = computeOwnerFundingPreview(walletRows, amount)
  const effectiveBatchCount = batchSummary.validCount ? batchSummary.count : 1
  const batchMaxAmount =
    Math.max(1, effectiveBatchCount) * VOUCHER_MAX_AMOUNT_USD
  const previewAmount = batchSummary.valid
    ? batchSummary.totalAmountUsd
    : amount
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
      const normalized = normalizeVoucherBatchResult(issued, {
        fallbackReason: vars.reason,
      })
      if (issued.replayed || !normalized) {
        let resolvedCount = vars.count
        if (issued.count && issued.count > 0) {
          resolvedCount = issued.count
        } else if (Array.isArray(issued.items) && issued.items.length > 0) {
          resolvedCount = issued.items.length
        }
        setReconciled({ ...issued, count: resolvedCount })
        invalidateVoucherQueries()
        return { replayed: true, count: resolvedCount }
      }
      setReconciled(null)
      setBatchResult(normalized)
      setResultOpen(true)
      intentRef.current = null
      setAmount('')
      setCountRaw('1')
      setReason('')
      invalidateVoucherQueries()
      return { replayed: false, count: normalized.count }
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
      intentRef.current = null
      setReconciled(null)
    },
  })

  const rows = list.data?.items ?? []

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
              reconciled !== null ||
              !batchSummary.valid ||
              !preview.valid ||
              (wallets.isSuccess && !preview.sufficient) ||
              reason.trim() === ''
            ) {
              return
            }
            const trimmedAmount = amount.trim()
            const trimmedReason = reason.trim()
            const payload = `site_customer:${trimmedAmount}:${batchSummary.count}:${trimmedReason}`
            if (intentRef.current?.payload !== payload) {
              intentRef.current = { payload, key: newIdempotencyKey() }
            }
            issue.mutate({
              amount: trimmedAmount,
              count: batchSummary.count,
              reason: trimmedReason,
              intentKey: intentRef.current.key,
            })
          }}
        >
          <VoucherBatchFields
            idPrefix='voucher'
            layout='grid'
            surface='bordered'
            amount={amount}
            count={countRaw}
            reason={reason}
            summary={batchSummary}
            amountPlaceholder='10.00'
            reasonPlaceholder={t('e.g. Customer campaign / offline top-up')}
            disabled={closing}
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
                reconciled !== null ||
                !batchSummary.valid ||
                !preview.valid ||
                (wallets.isSuccess && !preview.sufficient) ||
                reason.trim() === ''
              }
            >
              {batchSummary.count > 1
                ? t('Issue {{count}} codes', { count: batchSummary.count })
                : t('Issue code')}
            </Button>
            {batchResult && (
              <Button
                type='button'
                variant='outline'
                onClick={() => setResultOpen(true)}
              >
                {t('View last generated codes')}
              </Button>
            )}
          </div>

          {reconciled && (
            <VoucherReconcileBanner
              reconciled={reconciled}
              testId='owner-voucher-reconcile-banner'
              surface='bordered'
              cancelPending={cancelAndReplace.isPending}
              disableCancel={closing}
              onCancelSingle={(id) => {
                if (!closing) cancelAndReplace.mutate(id)
              }}
              onPrepareReplacement={() => {
                intentRef.current = null
                setReconciled(null)
              }}
              onFilterBatch={(batchNo) => {
                setBatchNoFilter(batchNo)
                setPage(1)
              }}
            />
          )}
        </form>
      </SettingsSection>

      <ContentSection
        title={t('Issued codes')}
        description={t(
          'Manage issued customer redemption codes and funding status.'
        )}
        actions={
          <>
            <Input
              aria-label={t('Batch number')}
              placeholder={t('Filter by batch number')}
              className='w-40'
              value={batchNoFilter}
              onChange={(event) => {
                setBatchNoFilter(event.target.value)
                setPage(1)
              }}
            />
            <NativeSelect
              aria-label={t('Status')}
              value={statusFilter}
              onChange={(event) => {
                setStatusFilter(event.target.value)
                setPage(1)
              }}
            >
              <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
              {VOUCHER_STATUSES.map((value) => (
                <NativeSelectOption key={value} value={value}>
                  {voucherStatusLabel(t, value)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={list.isFetching}
              onClick={() => void list.refetch()}
            >
              <RefreshCw
                className={
                  list.isFetching ? 'size-3.5 animate-spin' : 'size-3.5'
                }
                aria-hidden='true'
              />
              {t('Refresh')}
            </Button>
          </>
        }
      >
        {list.isError && <ErrorState onRetry={() => void list.refetch()} />}
        {list.isPending ? (
          <LoadingState />
        ) : (
          <>
            <VoucherListTable
              label={t('Issued codes')}
              rows={rows}
              busy={closing || freeze.isPending || cancel.isPending}
              showSource
              onFreeze={(voucher) => {
                if (!closing) freeze.mutate(voucher.id)
              }}
              onCancel={(voucher) => {
                if (!closing) cancel.mutate(voucher.id)
              }}
            />
            <PageSwitcher
              page={page}
              total={Number(list.data?.total) || 0}
              pageSize={PAGE_SIZE}
              onPageChange={setPage}
            />
          </>
        )}
      </ContentSection>

      <VoucherBatchResultDialog
        batch={batchResult}
        open={resultOpen}
        onOpenChange={setResultOpen}
      />
    </div>
  )
}
