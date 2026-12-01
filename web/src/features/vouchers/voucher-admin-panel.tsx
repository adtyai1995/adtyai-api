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
import {
  keepPreviousData,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { SITE_ADMIN_ROOT_KEY } from '@/lib/adty-query-keys'
import { handleServerError } from '@/lib/handle-server-error'

import {
  adtyVoucherKeys,
  cancelAdminVoucherById,
  freezeAdminVoucherById,
  getAdminVoucherIssuance,
  getAdminVouchersList,
  issueAdminVoucherBatch,
  saveAdminVoucherIssuanceLimit,
} from './api'
import { VoucherBatchFields } from './components/voucher-batch-fields'
import { VoucherListSection } from './components/voucher-list-section'
import { VoucherReconcileBanner } from './components/voucher-reconcile-banner'
import { useVoucherBatchController } from './hooks/use-voucher-batch-controller'
import { VoucherBatchResultDialog } from './voucher-batch-result-dialog'

const PAGE_SIZE = 20

/**
 * Main-site `/vouchers`: strictly scoped to main-site user redemption codes
 * (`purpose = 'main_user'`). Subsite margin recharge codes live in Reseller
 * Site Admin.
 */
export function VoucherAdminPanel() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const batch = useVoucherBatchController({ intentPrefix: 'vch-batch' })

  const [limit, setLimit] = useState('')
  const [statusFilter, setStatusFilter] = useState('')
  const [batchNoFilter, setBatchNoFilter] = useState('')
  const [page, setPage] = useState(1)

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
    mutationFn: async (limitUsd: string) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: { action: 'limit', limit_usd: limitUsd },
        title: t('Confirm it is you'),
        description: t(
          'Updating the voucher issuance limit requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await saveAdminVoucherIssuanceLimit(limitUsd, proof.proof_token)
      return true
    },
    onSuccess: (saved) => {
      if (!saved) return
      toast.success(t('Saved successfully'))
      setLimit('')
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const issue = useMutation({
    mutationFn: async (input: {
      amountUsd: string
      count: number
      reason: string
      intentKey: string
    }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: {
          action: 'issue',
          purpose: 'main_user',
          amount_usd: input.amountUsd,
          count: input.count,
        },
        title: t('Confirm it is you'),
        description: t(
          'Issuing redemption codes requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return issueAdminVoucherBatch(
        {
          purpose: 'main_user',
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
      })
      if (outcome.kind === 'issued') {
        toast.success(
          t('Issued {{count}} redemption code(s)', {
            count: outcome.batch.count,
          })
        )
      }
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const change = useMutation({
    mutationFn: async (input: { kind: 'freeze' | 'cancel'; id: number }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: { action: input.kind, voucher_id: input.id },
        title: t('Confirm it is you'),
        description:
          input.kind === 'freeze'
            ? t('Freezing a redemption code requires a fresh verification.')
            : t('Cancelling a redemption code requires a fresh verification.'),
      })
      if (!proof?.proof_token) return false
      if (input.kind === 'freeze') {
        await freezeAdminVoucherById(input.id, proof.proof_token)
      } else {
        await cancelAdminVoucherById(input.id, proof.proof_token)
      }
      return true
    },
    onSuccess: (changed, input) => {
      if (!changed) return
      if (input.kind === 'cancel') {
        batch.clearIfReconciledId(input.id)
      }
      toast.success(
        input.kind === 'freeze' ? t('Code frozen') : t('Code cancelled')
      )
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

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
              const limitTrimmed = limit.trim()
              if (limitTrimmed === '' || saveLimit.isPending) return
              saveLimit.mutate(limitTrimmed)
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
                `main_user:0:${trimmedAmount}:${batch.summary.count}:${trimmedReason}`
              )
              issue.mutate({
                amountUsd: trimmedAmount,
                count: batch.summary.count,
                reason: trimmedReason,
                intentKey,
              })
            }}
          >
            <VoucherBatchFields
              idPrefix='main-voucher'
              amount={batch.amount}
              count={batch.countRaw}
              reason={batch.reason}
              summary={batch.summary}
              amountPlaceholder='10.00'
              reasonPlaceholder={t('e.g. Activity / Compensation')}
              maxWidthClassName='max-w-md'
              onAmountChange={batch.setAmount}
              onCountChange={batch.setCountRaw}
              onReasonChange={batch.setReason}
            />

            <div className='flex flex-wrap items-center gap-2'>
              <Button
                type='submit'
                variant='brand'
                disabled={
                  issue.isPending ||
                  batch.reconciled !== null ||
                  !batch.summary.valid ||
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
                testId='voucher-reconcile-banner'
                cancelPending={change.isPending}
                onFilterBatch={(batchNo) => {
                  setBatchNoFilter(batchNo)
                  setPage(1)
                }}
                onCancelSingle={(id) => change.mutate({ kind: 'cancel', id })}
                onPrepareReplacement={batch.prepareReplacement}
              />
            )}
          </form>
        </SettingsSection>
      </div>

      <VoucherListSection
        title={t('Main-site user redemption codes')}
        description={t('Showing only main-site user redemption codes.')}
        rows={list.data?.items ?? []}
        total={Number(list.data?.total) || 0}
        page={page}
        pageSize={PAGE_SIZE}
        isPending={list.isPending}
        isFetching={list.isFetching}
        isError={list.isError}
        busy={change.isPending}
        batchNoFilter={batchNoFilter}
        statusFilter={statusFilter}
        batchInputClassName='w-44'
        onBatchNoFilterChange={setBatchNoFilter}
        onStatusFilterChange={setStatusFilter}
        onPageChange={setPage}
        onRefetch={() => void list.refetch()}
        onFreeze={(voucher) =>
          change.mutate({ kind: 'freeze', id: voucher.id })
        }
        onCancel={(voucher) =>
          change.mutate({ kind: 'cancel', id: voucher.id })
        }
      />

      <VoucherBatchResultDialog
        batch={batch.batchResult}
        open={batch.resultOpen && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && verification.isActive) return
          batch.setResultOpen(nextOpen)
        }}
      />

      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
