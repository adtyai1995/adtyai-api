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
import { keepPreviousData, useMutation, useQueryClient } from '@tanstack/react-query'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { RefreshCw } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  VOUCHER_STATUSES,
  voucherStatusLabel,
} from '@/features/vouchers/voucher-labels'
import { SITE_ADMIN_ROOT_KEY } from '@/lib/adty-query-keys'
import { PageSwitcher } from '@/components/data-table'
import { SettingsSection } from '@/components/settings/settings-section'
import { handleServerError } from '@/lib/handle-server-error'

import {
  adtyVoucherKeys,
  cancelAdminVoucherById,
  createVoucherBatchIntentKey,
  freezeAdminVoucherById,
  getAdminVoucherIssuance,
  getAdminVouchersList,
  issueAdminVoucherBatch,
  saveAdminVoucherIssuanceLimit,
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
import { VoucherListTable } from './voucher-list-table'

const PAGE_SIZE = 20

/**
 * Main-site `/vouchers`: strictly scoped to main-site user redemption codes
 * (`purpose = 'main_user'`). Subsite margin recharge codes live in Reseller
 * Site Admin.
 */
export function VoucherAdminPanel() {
  const { t } = useTranslation()
  const client = useQueryClient()

  const [limit, setLimit] = useState('')
  const [amount, setAmount] = useState('')
  const [countRaw, setCountRaw] = useState('1')
  const [reason, setReason] = useState('')
  const intentRef = useRef<{ signature: string; key: string } | null>(null)
  const [reconciled, setReconciled] = useState<VoucherBatchIssued | null>(null)
  const [batchResult, setBatchResult] = useState<NormalizedVoucherBatch | null>(
    null
  )
  const [resultOpen, setResultOpen] = useState(false)

  const [statusFilter, setStatusFilter] = useState('')
  const [batchNoFilter, setBatchNoFilter] = useState('')
  const [page, setPage] = useState(1)

  const batchSummary = computeVoucherBatchTotal(amount, countRaw)

  const issuance = useAuthQuery({
    queryKey: adtyVoucherKeys.adminIssuance,
    queryFn: getAdminVoucherIssuance,
  })

  const list = useAuthQuery({
    queryKey: adtyVoucherKeys.adminList({
      purpose: 'main_user',
      status: statusFilter,
      batch_no: batchNoFilter.trim(),
      page,
    }),
    queryFn: () =>
      getAdminVouchersList({
        purpose: 'main_user',
        status: statusFilter,
        batch_no: batchNoFilter.trim(),
        page,
        page_size: PAGE_SIZE,
      }),
    placeholderData: keepPreviousData,
  })

  const refresh = () => {
    void client.invalidateQueries({ queryKey: adtyVoucherKeys.all })
    void client.invalidateQueries({ queryKey: SITE_ADMIN_ROOT_KEY })
  }

  const saveLimit = useMutation({
    mutationFn: () => saveAdminVoucherIssuanceLimit(limit.trim()),
    onSuccess: () => {
      toast.success(t('Saved successfully'))
      setLimit('')
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const issue = useMutation({
    mutationFn: (input: {
      amountUsd: string
      count: number
      reason: string
      intentKey: string
    }) =>
      issueAdminVoucherBatch({
        purpose: 'main_user',
        amount_usd: input.amountUsd,
        count: input.count,
        reason: input.reason,
        intent_key: input.intentKey,
      }),
    onSuccess: (issued, input) => {
      const normalized = normalizeVoucherBatchResult(issued, {
        fallbackReason: input.reason,
      })
      if (issued.replayed || !normalized) {
        setReconciled(issued)
        refresh()
        return
      }
      intentRef.current = null
      setReconciled(null)
      setBatchResult(normalized)
      setResultOpen(true)
      setAmount('')
      setCountRaw('1')
      setReason('')
      toast.success(
        t('Issued {{count}} redemption code(s)', { count: normalized.count })
      )
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const change = useMutation({
    mutationFn: (input: { kind: 'freeze' | 'cancel'; id: number }) =>
      input.kind === 'freeze'
        ? freezeAdminVoucherById(input.id)
        : cancelAdminVoucherById(input.id),
    onSuccess: (_data, input) => {
      if (input.kind === 'cancel' && reconciled?.id === input.id) {
        intentRef.current = null
        setReconciled(null)
      }
      toast.success(
        input.kind === 'freeze' ? t('Code frozen') : t('Code cancelled')
      )
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const rows = list.data?.items ?? []

  return (
    <div className='flex flex-col gap-8'>
      {issuance.isPending && <LoadingState />}
      {issuance.isError && (
        <ErrorState onRetry={() => void issuance.refetch()} />
      )}
      {issuance.data && (
        <dl
          aria-label={t('Main-site issuance limit')}
          className='border-border bg-border grid grid-cols-1 gap-px overflow-hidden rounded-[14px] border sm:grid-cols-3'
        >
          <div className='bg-card flex flex-col gap-2 px-5 py-4'>
            <dt className='text-dim text-[12px] leading-none'>{t('Limit')}</dt>
            <dd className='font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
              ${issuance.data.limit_usd}
            </dd>
          </div>
          <div className='bg-card flex flex-col gap-2 px-5 py-4'>
            <dt className='text-dim text-[12px] leading-none'>
              {t('Held by unredeemed codes')}
            </dt>
            <dd className='font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
              ${issuance.data.frozen_usd}
            </dd>
          </div>
          <div className='bg-card flex flex-col gap-2 px-5 py-4'>
            <dt className='text-dim text-[12px] leading-none'>
              {t('Redeemed')}
            </dt>
            <dd className='font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
              ${issuance.data.spent_usd}
            </dd>
          </div>
        </dl>
      )}

      <div className='grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)]'>
        <SettingsSection
          title={t('Main-site issuance limit')}
          description={t(
            'Main-site user codes and site margin codes are both counted against this limit. Codes cannot be issued until it is set.'
          )}
        >
          <form
            className='flex flex-wrap items-end gap-2.5'
            onSubmit={(event) => {
              event.preventDefault()
              if (limit.trim() === '' || saveLimit.isPending) return
              saveLimit.mutate()
            }}
          >
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor='voucher-limit'>{t('New limit (USD)')}</Label>
              <Input
                id='voucher-limit'
                className='w-44'
                inputMode='decimal'
                placeholder='1000.00'
                value={limit}
                onChange={(event) => setLimit(event.target.value)}
              />
            </div>
            <Button
              type='submit'
              variant='outline'
              disabled={saveLimit.isPending || limit.trim() === ''}
            >
              {t('Save')}
            </Button>
          </form>
        </SettingsSection>

        <SettingsSection
          title={t('Issue main-site user redemption codes')}
          description={t(
            'Only main-site users can redeem these codes in their wallet. Generate 1 to 100 codes per batch; plaintext codes are shown once.'
          )}
        >
          <form
            className='flex flex-col gap-4'
            onSubmit={(event) => {
              event.preventDefault()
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
              const signature = `main_user:0:${trimmedAmount}:${batchSummary.count}:${trimmedReason}`
              if (intentRef.current?.signature !== signature) {
                intentRef.current = {
                  signature,
                  key: createVoucherBatchIntentKey(),
                }
              }
              issue.mutate({
                amountUsd: trimmedAmount,
                count: batchSummary.count,
                reason: trimmedReason,
                intentKey: intentRef.current.key,
              })
            }}
          >
            <VoucherBatchFields
              idPrefix='main-voucher'
              amount={amount}
              count={countRaw}
              reason={reason}
              summary={batchSummary}
              amountPlaceholder='10.00'
              reasonPlaceholder={t('e.g. Activity / Compensation')}
              maxWidthClassName='max-w-md'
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

            <div className='flex flex-wrap items-center gap-2'>
              <Button
                type='submit'
                variant='brand'
                disabled={
                  issue.isPending ||
                  reconciled !== null ||
                  !batchSummary.valid ||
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
                testId='voucher-reconcile-banner'
                cancelPending={change.isPending}
                onFilterBatch={(batchNo) => {
                  setBatchNoFilter(batchNo)
                  setPage(1)
                }}
                onCancelSingle={(id) => change.mutate({ kind: 'cancel', id })}
                onPrepareReplacement={() => {
                  intentRef.current = null
                  setReconciled(null)
                }}
              />
            )}
          </form>
        </SettingsSection>
      </div>

      <ContentSection
        title={t('Main-site user redemption codes')}
        description={t('Showing only main-site user redemption codes.')}
        actions={
          <>
            <Input
              aria-label={t('Batch number')}
              placeholder={t('Filter by batch number')}
              className='w-44'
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
              label={t('Main-site user redemption codes')}
              rows={rows}
              busy={change.isPending}
              onFreeze={(voucher) =>
                change.mutate({ kind: 'freeze', id: voucher.id })
              }
              onCancel={(voucher) =>
                change.mutate({ kind: 'cancel', id: voucher.id })
              }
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
