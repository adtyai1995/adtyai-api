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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ImagePreviewDialog } from '@/components/image-preview-dialog'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { WithdrawalQrThumbnail } from '@/components/withdrawal-proof-cell'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { UsdtPayoutVerification } from '@/features/referral/shared/commission-withdrawal-dialogs'
import { siteWithdrawalStatusLabel } from '@/features/reseller/shared/site-wallet-labels'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsdUnits, parseUsdUnitsOrZero } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { usdtNetworkLabel } from '@/lib/withdrawal-shared'
import { useAuthStore } from '@/stores/auth-store'

import {
  getAdminSiteWithdrawals,
  markSiteWithdrawalPaid,
  markSiteWithdrawalPaying,
  recallSiteWithdrawal,
  rejectSiteWithdrawal,
  siteAdminKeys,
  type AdminSiteWithdrawal,
} from '../api'

const PAGE_SIZE = 20
const STATUSES = ['pending', 'paying', 'paid', 'rejected', 'cancelled'] as const

type Action =
  | { kind: 'paying'; row: AdminSiteWithdrawal }
  | { kind: 'paid'; row: AdminSiteWithdrawal }
  | { kind: 'reject'; row: AdminSiteWithdrawal }
  | { kind: 'recall' | 'failed'; row: AdminSiteWithdrawal }

function statusVariant(status: string) {
  if (status === 'paid') return 'success' as const
  if (status === 'pending' || status === 'paying') return 'warning' as const
  if (status === 'rejected') return 'danger' as const
  return 'neutral' as const
}

function isMarginRefundRow(row?: AdminSiteWithdrawal | null): boolean {
  return row?.domain === 'site_owner_margin_refund'
}

/**
 * Root reviews site earnings withdrawals and archived margin refunds:
 * pending → paying → paid, or reject (pending or paying), which returns the
 * amount to the originating site wallet (earnings or margin). Money moves
 * offline; USDT payouts need the transaction hash.
 */
export function SiteWithdrawalsPanel() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const isRoot = useAuthStore((s) => s.auth.user?.role === ROLE.SUPER_ADMIN)
  const [status, setStatus] = useState('pending')
  const [page, setPage] = useState(1)
  const [action, setAction] = useState<Action | null>(null)
  const [txId, setTxId] = useState('')
  const [proof, setProof] = useState('')
  const [reason, setReason] = useState('')
  const [previewQrUrl, setPreviewQrUrl] = useState<string | null>(null)
  const query = useAuthQuery({
    queryKey: siteAdminKeys.list('site-withdrawals', { status, page }),
    queryFn: () => getAdminSiteWithdrawals(status, page, PAGE_SIZE),
    placeholderData: keepPreviousData,
    enabled: isRoot,
  })
  const rows = Array.isArray(query.data?.items) ? query.data.items : []
  const open = (next: Action) => {
    setTxId('')
    setProof('')
    setReason('')
    setAction(next)
  }
  const mutation = useMutation({
    mutationFn: async (next: Action): Promise<boolean> => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const trimmedReason = reason.trim()
      const trimmedTxId = txId.trim()
      const trimmedProof = proof.trim()
      const reviewAction = next.kind === 'failed' ? 'recall' : next.kind
      const context: {
        id: number
        action: 'paying' | 'recall' | 'reject' | 'paid'
        attempt_number?: number
        reason?: string
        tx_id?: string
        proof?: string
      } = {
        id: next.row.id,
        action: reviewAction,
      }
      if (next.kind === 'paying') {
        if (next.row.attempt_number > 0) {
          context.attempt_number = next.row.attempt_number
        }
      } else if (next.kind === 'paid') {
        if (next.row.attempt_number > 0) {
          context.attempt_number = next.row.attempt_number
        }
        if (trimmedTxId) context.tx_id = trimmedTxId
        if (trimmedProof) context.proof = trimmedProof
      } else if (next.kind === 'recall' || next.kind === 'failed') {
        if (next.row.attempt_number > 0) {
          context.attempt_number = next.row.attempt_number
        }
        if (trimmedReason) context.reason = trimmedReason
        if (next.kind === 'failed' && trimmedTxId) context.tx_id = trimmedTxId
      } else if (trimmedReason) {
        context.reason = trimmedReason
      }
      const securityProof = await verification.requestVerification({
        scope: 'adty.site_withdrawal.review',
        context,
        title: t('Confirm it is you'),
        description: t(
          'Reviewing a site withdrawal requires a fresh verification.'
        ),
      })
      if (!securityProof?.proof_token) return false
      const proofToken = securityProof.proof_token
      if (next.kind === 'paying') {
        await markSiteWithdrawalPaying(
          next.row.id,
          next.row.attempt_number,
          proofToken
        )
        return true
      }
      if (next.kind === 'paid') {
        await markSiteWithdrawalPaid(
          next.row.id,
          {
            attempt_number: next.row.attempt_number,
            tx_id: trimmedTxId,
            proof: trimmedProof,
          },
          proofToken
        )
        return true
      }
      if (next.kind === 'recall' || next.kind === 'failed') {
        await recallSiteWithdrawal(
          next.row.id,
          trimmedReason,
          next.row.attempt_number,
          next.kind === 'failed' ? trimmedTxId : '',
          proofToken
        )
        return true
      }
      await rejectSiteWithdrawal(next.row.id, trimmedReason, proofToken)
      return true
    },
    onSuccess: (completed, next) => {
      if (!completed) return
      const done = {
        paying: t('Marked as paying'),
        paid: t('Payout recorded'),
        reject: t('Withdrawal rejected'),
        recall: t('Withdrawal recalled to pending'),
        failed: t('Payout failure recorded'),
      }
      toast.success(done[next.kind])
      setAction(null)
      void client.invalidateQueries({ queryKey: siteAdminKeys.all })
      void invalidateSidebarBadges(client)
    },
    onError: (error) => handleServerError(error),
  })
  const paidReady =
    action?.kind === 'paid' &&
    (action.row.method === 'usdt'
      ? txId.trim() !== ''
      : txId.trim() !== '' || proof.trim() !== '')

  const dialogConfig = (() => {
    const marginRefund = isMarginRefundRow(action?.row)
    if (action?.kind === 'paid') {
      return {
        title: t('Record payout'),
        description: t(
          'Enter the transaction hash. USDT payouts require the transaction hash.'
        ),
        submitText: t('Record payout'),
        variant: 'brand' as const,
      }
    }
    if (action?.kind === 'failed') {
      return {
        title: t('Confirm failed payout'),
        description: t('Enter the failed payout reference'),
        submitText: t('Confirm failed payout'),
        variant: 'destructive' as const,
      }
    }
    if (action?.kind === 'recall') {
      return {
        title: t('Recall to pending'),
        description: marginRefund
          ? t(
              'The request returns to pending review with the margin still frozen.'
            )
          : t(
              'The request returns to pending review with the earnings still frozen.'
            ),
        submitText: t('Recall to pending'),
        variant: 'brand' as const,
      }
    }
    return {
      title: marginRefund ? t('Reject margin refund') : t('Reject withdrawal'),
      description: marginRefund
        ? t('The amount returns to the site margin wallet.')
        : t('The amount returns to the site earnings wallet.'),
      submitText: t('Reject'),
      variant: 'destructive' as const,
    }
  })()

  if (!isRoot) return null

  return (
    <ContentSection
      title={t('Site withdrawals')}
      description={t(
        'Pay site owners offline, then record it here. Rejecting returns the amount to the site earnings wallet.'
      )}
      actions={
        <NativeSelect
          aria-label={t('Status')}
          value={status}
          onChange={(event) => {
            setStatus(event.target.value)
            setPage(1)
          }}
        >
          <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
          {STATUSES.map((value) => (
            <NativeSelectOption key={value} value={value}>
              {siteWithdrawalStatusLabel(t, value)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      }
    >
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isPending ? (
        <LoadingState />
      ) : (
        query.data && (
          <>
            <StaticDataTable
              tableClassName='min-w-[960px]'
              tableProps={{ 'aria-label': t('Site withdrawals') }}
              data={rows}
              getRowKey={(row) => String(row.id)}
              emptyContent={
                <EmptyState className='min-h-24' title={t('No withdrawals')} />
              }
              columns={[
                {
                  id: 'time',
                  header: t('Requested at'),
                  cell: (row) => formatTimestamp(row.created_at),
                },
                {
                  id: 'site',
                  header: t('Site'),
                  cell: (row) => (
                    <div className='flex flex-col gap-0.5'>
                      <div className='flex flex-wrap items-center gap-1.5'>
                        <span>{row.subdomain || `#${row.site_id}`}</span>
                        {isMarginRefundRow(row) && (
                          <StatusBadge
                            label={t('Margin refund')}
                            variant='neutral'
                            copyable={false}
                          />
                        )}
                      </div>
                      <span className='text-muted-foreground text-xs'>
                        {t('Owner')}:{' '}
                        {formatUserIdentity(
                          row.owner_user_id,
                          row.owner_username
                        )}
                      </span>
                    </div>
                  ),
                },
                {
                  id: 'amount',
                  header: t('Amount'),
                  cell: (row) => (
                    <div className='flex flex-col tabular-nums'>
                      <span>{row.amount_usd} USD</span>
                      <span className='text-muted-foreground text-xs'>
                        {t('Withdrawal fee')} {row.fee_usd} · {t('Net')}{' '}
                        {row.net_usd}
                      </span>
                    </div>
                  ),
                },
                {
                  id: 'payout',
                  header: t('Payout'),
                  cell: (row) => {
                    const supplement = parseUsdUnitsOrZero(
                      row.platform_supplement_usd
                    )
                    return (
                      <div className='flex flex-col tabular-nums'>
                        <span>
                          {row.payout_amount} {row.payout_currency}
                        </span>
                        <span className='text-muted-foreground text-xs'>
                          {t('Exchange rate')} {row.rate}
                        </span>
                        {supplement > 0n && (
                          <span className='text-muted-foreground text-xs'>
                            {t('Platform supplement')}{' '}
                            {formatUsdUnits(supplement)} USD
                          </span>
                        )}
                      </div>
                    )
                  },
                },
                {
                  id: 'account',
                  header: t('Payee'),
                  cell: (row) => (
                    <div className='flex items-start gap-2.5'>
                      <WithdrawalQrThumbnail
                        url={row.qr_image_url}
                        sizeClassName='h-16 w-16'
                        onPreview={setPreviewQrUrl}
                      />
                      <div className='flex flex-col gap-0.5'>
                        <span className='font-medium'>
                          {row.method === 'usdt'
                            ? `USDT · ${usdtNetworkLabel(row.network)}`
                            : t('Alipay')}
                        </span>
                        {row.account_no && (
                          <div className='flex items-center gap-1'>
                            <span className='font-mono text-xs break-all'>
                              {row.account_no}
                            </span>
                            <CopyButton
                              value={row.account_no}
                              size='icon'
                              aria-label={t('Copy account')}
                            />
                          </div>
                        )}
                        {row.account_name && (
                          <span className='text-muted-foreground text-xs'>
                            {row.account_name}
                          </span>
                        )}
                      </div>
                    </div>
                  ),
                },
                {
                  id: 'status',
                  header: t('Status'),
                  cell: (row) => (
                    <div className='flex flex-col gap-0.5'>
                      <StatusBadge
                        label={siteWithdrawalStatusLabel(t, row.status)}
                        variant={statusVariant(row.status)}
                        copyable={false}
                      />
                      {(row.tx_id || row.proof_note) && (
                        <span className='text-muted-foreground font-mono text-xs break-all'>
                          {row.tx_id || row.proof_note}
                        </span>
                      )}
                    </div>
                  ),
                },
                {
                  id: 'actions',
                  header: t('Actions'),
                  className: 'text-right',
                  cellClassName: 'text-right',
                  cell: (row) => (
                    <div className='flex justify-end gap-1'>
                      {row.status === 'pending' && !row.attempt_open && (
                        <Button
                          size='sm'
                          variant='outline'
                          onClick={() => open({ kind: 'paying', row })}
                        >
                          {t('Mark paying')}
                        </Button>
                      )}
                      {(row.status === 'paying' || row.attempt_open) && (
                        <>
                          <Button
                            size='sm'
                            onClick={() => open({ kind: 'paid', row })}
                          >
                            {t('Record payout')}
                          </Button>
                          <Button
                            size='sm'
                            variant='outline'
                            onClick={() => open({ kind: 'failed', row })}
                          >
                            {t('Confirm failed payout')}
                          </Button>
                          {row.status === 'paying' && (
                            <Button
                              size='sm'
                              variant='outline'
                              onClick={() => open({ kind: 'recall', row })}
                            >
                              {t('Recall to pending')}
                            </Button>
                          )}
                        </>
                      )}
                      {row.status === 'pending' && !row.attempt_open && (
                        <Button
                          size='sm'
                          variant='outline'
                          onClick={() => open({ kind: 'reject', row })}
                        >
                          {t('Reject')}
                        </Button>
                      )}
                    </div>
                  ),
                },
              ]}
            />
            <PageSwitcher
              page={page}
              total={Number(query.data.total) || 0}
              pageSize={PAGE_SIZE}
              onPageChange={setPage}
            />
          </>
        )
      )}
      <ConfirmDialog
        open={action?.kind === 'paying' && !verification.isActive}
        onOpenChange={(value) => {
          if (!value && !mutation.isPending && !verification.isActive) {
            setAction(null)
          }
        }}
        title={t('Mark as paying')}
        desc={t(
          'The owner can no longer cancel this request. Record the payout after the money is sent.'
        )}
        confirmText={t('Mark paying')}
        isLoading={mutation.isPending}
        handleConfirm={() => action && mutation.mutate(action)}
      />
      <Dialog
        open={
          (action?.kind === 'paid' ||
            action?.kind === 'reject' ||
            action?.kind === 'failed' ||
            action?.kind === 'recall') &&
          !verification.isActive
        }
        onOpenChange={(value) => {
          if (!value && !mutation.isPending && !verification.isActive) {
            setAction(null)
          }
        }}
        title={dialogConfig.title}
        description={dialogConfig.description}
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              variant='outline'
              disabled={mutation.isPending}
              onClick={() => setAction(null)}
            >
              {t('Cancel')}
            </Button>
            <Button
              variant={dialogConfig.variant}
              disabled={
                mutation.isPending ||
                (action?.kind === 'paid' ? !paidReady : reason.trim() === '') ||
                (action?.kind === 'failed' && !txId.trim())
              }
              onClick={() => action && mutation.mutate(action)}
            >
              {dialogConfig.submitText}
            </Button>
          </>
        }
      >
        {action && (
          <div className='flex items-start justify-between gap-3'>
            <div className='flex flex-col gap-0.5'>
              <p className='text-sm tabular-nums'>
                {action.row.subdomain || `#${action.row.site_id}`} ·{' '}
                {action.row.payout_amount} {action.row.payout_currency}
              </p>
              <p className='text-muted-foreground text-xs'>
                {t('Owner')}:{' '}
                {formatUserIdentity(
                  action.row.owner_user_id,
                  action.row.owner_username
                )}
              </p>
            </div>
            {action.kind === 'paid' && (
              <WithdrawalQrThumbnail
                url={action.row.qr_image_url}
                sizeClassName='h-24 w-24'
                onPreview={setPreviewQrUrl}
              />
            )}
          </div>
        )}
        {action?.kind === 'failed' && (
          <div className='space-y-2'>
            <Label htmlFor='site-withdraw-failure-ref'>
              {t('Failed payout reference')}
            </Label>
            <Input
              id='site-withdraw-failure-ref'
              value={txId}
              onChange={(e) => setTxId(e.target.value)}
            />
          </div>
        )}
        {action?.kind === 'paid' ? (
          <>
            {action.row.method === 'usdt' && (
              <UsdtPayoutVerification
                network={action.row.network}
                address={action.row.account_no}
                payout={`${action.row.payout_amount} ${action.row.payout_currency}`}
              />
            )}
            <div className='space-y-2'>
              <Label htmlFor='site-withdraw-tx'>{t('Transaction hash')}</Label>
              <Input
                id='site-withdraw-tx'
                value={txId}
                onChange={(event) => setTxId(event.target.value)}
              />
            </div>
            <div className='space-y-2'>
              <Label htmlFor='site-withdraw-proof'>
                {t('Transfer reference or note')}
              </Label>
              <Input
                id='site-withdraw-proof'
                value={proof}
                onChange={(event) => setProof(event.target.value)}
              />
            </div>
          </>
        ) : (
          <div className='space-y-2'>
            <Label htmlFor='site-withdraw-reason'>
              {t('Reason (required)')}
            </Label>
            <Textarea
              id='site-withdraw-reason'
              value={reason}
              rows={3}
              onChange={(event) => setReason(event.target.value)}
            />
          </div>
        )}
      </Dialog>
      <ImagePreviewDialog
        open={previewQrUrl !== null}
        onOpenChange={(open) => {
          if (!open) setPreviewQrUrl(null)
        }}
        src={previewQrUrl}
        title={t('Payment QR code')}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </ContentSection>
  )
}
