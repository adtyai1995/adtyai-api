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
import { X } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CopyButton } from '@/components/copy-button'
import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ImagePreviewDialog } from '@/components/image-preview-dialog'
import { ContentSection } from '@/components/layout'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { uploadReferralAsset } from '@/features/referral/api'
import {
  WITHDRAWAL_STATUS_LABELS,
  WITHDRAWAL_STATUS_VARIANTS,
} from '@/features/referral/lib/labels'
import { UsdtPayoutVerification } from '@/features/referral/shared/commission-withdrawal-dialogs'
import { CommissionWithdrawalPayeeCell } from '@/features/referral/shared/commission-withdrawal-payee-cell'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp, getCachedNumberFormat } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'
import { isSafeAssetOrHttpUrl } from '@/lib/url-validation'

import {
  ADMIN_REFERRAL_PAGE_SIZE,
  adminReferralKeys,
  getAdminWithdrawals,
  payWithdrawal,
  reviewWithdrawal,
  type AdminReferralWithdrawal,
} from '../api'
import { payoutText } from '../lib/payout'

type ImagePreviewInfo = {
  url: string
  title: string
  subtitle?: string
}

export function WithdrawalPanel(props: {
  canReview: boolean
  canPayout: boolean
  status?: string
  onStatusChange?: (status: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [ownStatus, setOwnStatus] = useState('pending')
  const status = props.status ?? ownStatus
  const [page, setPage] = useState(1)
  const [rejecting, setRejecting] = useState<AdminReferralWithdrawal | null>(
    null
  )
  const [paying, setPaying] = useState<AdminReferralWithdrawal | null>(null)
  const [previewImage, setPreviewImage] = useState<ImagePreviewInfo | null>(
    null
  )
  const [reason, setReason] = useState('')
  const [txnNo, setTxnNo] = useState('')
  const [proofUrl, setProofUrl] = useState('')
  const proofFileRef = useRef<HTMLInputElement | null>(null)
  const activePayingIdRef = useRef<number | null>(null)
  const resetPayForm = () => {
    setTxnNo('')
    setProofUrl('')
    if (proofFileRef.current) proofFileRef.current.value = ''
  }
  const openPaying = (row: AdminReferralWithdrawal) => {
    activePayingIdRef.current = row.id
    resetPayForm()
    setPaying(row)
  }
  const closePaying = () => {
    activePayingIdRef.current = null
    setPaying(null)
    resetPayForm()
  }
  const openRejecting = (row: AdminReferralWithdrawal) => {
    setReason('')
    setRejecting(row)
  }
  const closeRejecting = () => {
    setRejecting(null)
    setReason('')
  }
  const params = { p: page, status }
  const query = useAuthQuery({
    queryKey: adminReferralKeys.list('withdrawals', params),
    queryFn: () => getAdminWithdrawals(params),
  })
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: adminReferralKeys.all })
    void invalidateSidebarBadges(queryClient)
  }
  const review = useMutation({
    mutationFn: async (input: {
      row: AdminReferralWithdrawal
      approve: boolean
    }) => {
      const securityProof = await verification.requestVerification({
        scope: 'adty.referral.admin.write',
        context: {
          action: 'withdrawal.review',
          target_id: input.row.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Reviewing a referral withdrawal requires a fresh verification.'
        ),
      })
      if (!securityProof?.proof_token) return { cancelled: true as const }
      await reviewWithdrawal(
        input.row.id,
        { approve: input.approve, reason },
        securityProof.proof_token
      )
      return { cancelled: false as const }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      toast.success(t('Saved successfully'))
      closeRejecting()
      void refresh()
    },
    onError: (err) => handleServerError(err),
  })
  const pay = useMutation({
    mutationFn: async (row: AdminReferralWithdrawal) => {
      const securityProof = await verification.requestVerification({
        scope: 'adty.referral.admin.write',
        context: {
          action: 'withdrawal.pay',
          target_id: row.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Marking a referral withdrawal as paid requires a fresh verification.'
        ),
      })
      if (!securityProof?.proof_token) return { cancelled: true as const }
      await payWithdrawal(
        row.id,
        {
          txn_no: txnNo.trim(),
          proof_url: proofUrl,
          note: '',
        },
        securityProof.proof_token
      )
      return { cancelled: false as const }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      toast.success(t('Marked as paid'))
      closePaying()
      void refresh()
    },
    onError: (err) => handleServerError(err),
  })
  const upload = useMutation({
    mutationFn: (input: { file: File; withdrawalId: number }) =>
      uploadReferralAsset(input.file, '/api/user/admin/referral/upload'),
    onSuccess: (url, input) => {
      if (activePayingIdRef.current === input.withdrawalId) {
        setProofUrl(url)
        toast.success(t('Payment proof uploaded'))
      }
    },
    onError: (err) => handleServerError(err),
  })

  let payMissingEvidence = false
  if (paying?.account_type === 'usdt') {
    payMissingEvidence = txnNo.trim() === ''
  } else if (paying?.account_type === 'alipay') {
    payMissingEvidence = txnNo.trim() === '' && proofUrl.trim() === ''
  }
  let payDescription = ''
  if (paying?.account_type === 'usdt') {
    const amount = getCachedNumberFormat(locale, {
      minimumFractionDigits: 2,
      maximumFractionDigits: 8,
      useGrouping: false,
    }).format(paying.net_amount)
    payDescription = `${amount} USDT`
  } else if (paying) {
    payDescription = payoutText(paying, formatUsd(paying.amount, locale))
  }

  if (query.isError && !query.data) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }

  return (
    <ContentSection
      title={t('Withdrawals')}
      actions={
        <NativeSelect
          className='w-48'
          aria-label={t('Status')}
          value={status}
          onChange={(event) => {
            const changeStatus = props.onStatusChange ?? setOwnStatus
            changeStatus(event.target.value)
            setPage(1)
          }}
        >
          {props.canReview && props.canPayout && (
            <NativeSelectOption value='actionable'>
              {t('Awaiting review or payment')}
            </NativeSelectOption>
          )}
          <NativeSelectOption value=''>{t('All statuses')}</NativeSelectOption>
          {Object.entries(WITHDRAWAL_STATUS_LABELS).map(([value, label]) => (
            <NativeSelectOption key={value} value={value}>
              {t(label)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      }
    >
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      <StaticDataTable
        tableClassName='min-w-[1000px]'
        tableProps={{ 'aria-label': t('Withdrawals') }}
        data={query.data?.items ?? []}
        getRowKey={(row) => String(row.id)}
        emptyContent={
          <EmptyState className='min-h-32' title={t('No withdrawals yet')} />
        }
        columns={[
          {
            id: 'time',
            header: t('Time'),
            cell: (row) => formatTimestamp(row.submitted_at),
          },
          {
            id: 'user',
            header: t('User'),
            cellClassName: 'tabular-nums',
            cell: (row) => formatUserIdentity(row.user_id, row.username),
          },
          {
            id: 'payee',
            header: t('Pay to'),
            cell: (row) => (
              <CommissionWithdrawalPayeeCell
                row={{
                  method: row.account_type,
                  network: row.account_network,
                  account_no: row.account_no,
                  account_name: row.account_name,
                  qr_image_url: row.qr_image_url,
                }}
                onPreviewImage={(info) =>
                  setPreviewImage({
                    url: info.url,
                    title: info.title,
                    subtitle: info.description,
                  })
                }
              />
            ),
          },
          {
            id: 'payout',
            header: t('Amount to pay'),
            cell: (row) => {
              const usdText = formatUsd(
                row.amount,
                locale,
                row.account_type === 'usdt' ? 6 : 2
              )
              return (
                <div className='flex flex-col'>
                  <span className='font-semibold' data-testid='payout'>
                    {payoutText(row, usdText)}
                  </span>
                  <span className='text-muted-foreground text-xs'>
                    {usdText}
                  </span>
                </div>
              )
            },
          },
          {
            id: 'status',
            header: t('Status'),
            cell: (row) => (
              <div className='flex flex-col items-start gap-1'>
                <StatusBadge
                  label={t(WITHDRAWAL_STATUS_LABELS[row.status])}
                  variant={WITHDRAWAL_STATUS_VARIANTS[row.status]}
                />
                {row.payment_txn_no && (
                  <span className='font-mono text-xs break-all'>
                    {row.payment_txn_no}
                  </span>
                )}
                {isSafeAssetOrHttpUrl(row.payment_proof_url) && (
                  <button
                    type='button'
                    className='inline-flex cursor-zoom-in items-center gap-1.5 rounded-md border bg-white p-1 text-xs transition hover:opacity-80'
                    aria-label={t('Preview payment proof')}
                    onClick={() =>
                      setPreviewImage({
                        url: row.payment_proof_url.trim(),
                        title: t('Payment proof'),
                        subtitle: formatUserIdentity(row.user_id, row.username),
                      })
                    }
                  >
                    <img
                      src={row.payment_proof_url.trim()}
                      alt={t('Payment proof')}
                      className='h-10 w-10 rounded object-contain'
                    />
                    <span className='text-foreground pr-1'>
                      {t('Payment proof')}
                    </span>
                  </button>
                )}
                {row.status === 'paid' &&
                  (Boolean(row.paid_by) || Boolean(row.paid_by_username)) && (
                    <span className='text-muted-foreground text-[11px] tabular-nums'>
                      {t('Payment recorded by')}{' '}
                      {formatUserIdentity(
                        row.paid_by ?? 0,
                        row.paid_by_username
                      )}
                      {row.paid_at > 0
                        ? ` · ${formatTimestamp(row.paid_at)}`
                        : ''}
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
                {props.canReview && row.status === 'pending' && (
                  <>
                    <Button
                      size='sm'
                      disabled={review.isPending || verification.isActive}
                      onClick={() => review.mutate({ row, approve: true })}
                    >
                      {t('Approve')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={review.isPending || verification.isActive}
                      onClick={() => openRejecting(row)}
                    >
                      {t('Reject')}
                    </Button>
                  </>
                )}
                {row.status === 'approved' && (
                  <>
                    {props.canPayout && (
                      <Button
                        size='sm'
                        disabled={pay.isPending || verification.isActive}
                        onClick={() => openPaying(row)}
                      >
                        {t('Mark as paid')}
                      </Button>
                    )}
                    {props.canReview && (
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={review.isPending || verification.isActive}
                        onClick={() => openRejecting(row)}
                      >
                        {t('Reject')}
                      </Button>
                    )}
                  </>
                )}
              </div>
            ),
          },
        ]}
      />
      <PageSwitcher
        page={page}
        total={query.data?.total ?? 0}
        pageSize={ADMIN_REFERRAL_PAGE_SIZE}
        onPageChange={setPage}
      />

      <Dialog
        open={rejecting !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !review.isPending && !verification.isActive) {
            closeRejecting()
          }
        }}
        title={t('Reject the withdrawal')}
        footer={
          <Button
            variant='destructive'
            disabled={
              reason.trim() === '' || review.isPending || verification.isActive
            }
            onClick={() =>
              rejecting && review.mutate({ row: rejecting, approve: false })
            }
          >
            {t('Reject')}
          </Button>
        }
      >
        <div className='space-y-2'>
          <Label htmlFor='reject-reason'>{t('Reason')}</Label>
          <Textarea
            id='reject-reason'
            value={reason}
            onChange={(event) => setReason(event.target.value)}
          />
        </div>
      </Dialog>

      <Dialog
        open={paying !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !pay.isPending && !verification.isActive) {
            closePaying()
          }
        }}
        title={t('Mark as paid')}
        description={payDescription}
        footer={
          <Button
            variant='brand'
            disabled={
              !paying ||
              pay.isPending ||
              upload.isPending ||
              verification.isActive ||
              payMissingEvidence
            }
            onClick={() => paying && pay.mutate(paying)}
          >
            {t('Confirm')}
          </Button>
        }
      >
        <div className='space-y-4'>
          {paying?.account_type === 'usdt' && (
            <UsdtPayoutVerification
              network={paying.account_network}
              address={paying.account_no}
              payout={payDescription}
            />
          )}
          {paying?.account_type === 'alipay' && (
            <div className='bg-muted/40 flex flex-wrap items-start justify-between gap-3 rounded-lg border p-3'>
              <div className='flex min-w-0 flex-1 flex-col gap-1 text-sm'>
                <span className='text-muted-foreground text-xs'>
                  {t('Alipay payee details')}
                </span>
                {paying.account_name && (
                  <div className='font-medium'>{paying.account_name}</div>
                )}
                {paying.account_no && (
                  <div className='flex items-center gap-1'>
                    <span className='font-mono text-xs break-all'>
                      {paying.account_no}
                    </span>
                    <CopyButton
                      value={paying.account_no}
                      size='icon'
                      aria-label={t('Copy account')}
                    />
                  </div>
                )}
              </div>
              {isSafeAssetOrHttpUrl(paying.qr_image_url) && (
                <button
                  type='button'
                  className='shrink-0 cursor-zoom-in rounded-md border bg-white p-1 transition hover:opacity-80'
                  aria-label={t('Preview payment QR code')}
                  onClick={() =>
                    setPreviewImage({
                      url: paying.qr_image_url.trim(),
                      title: t('Payment QR code'),
                      subtitle: [paying.account_name, paying.account_no]
                        .filter(Boolean)
                        .join(' · '),
                    })
                  }
                >
                  <img
                    src={paying.qr_image_url.trim()}
                    alt={t('Payment QR code')}
                    className='h-28 w-28 object-contain'
                  />
                </button>
              )}
            </div>
          )}
          {(paying?.account_type === 'usdt' ||
            paying?.account_type === 'alipay') && (
            <div className='space-y-2'>
              <Label htmlFor='pay-txn'>
                {paying.account_type === 'usdt'
                  ? t('Transaction hash')
                  : t('Transfer reference')}
              </Label>
              <Input
                id='pay-txn'
                autoComplete='off'
                value={txnNo}
                onChange={(event) => setTxnNo(event.target.value)}
              />
            </div>
          )}
          <div className='space-y-2'>
            <Label htmlFor='pay-proof'>{t('Payment proof')}</Label>
            <Input
              ref={proofFileRef}
              id='pay-proof'
              type='file'
              accept='image/png,image/jpeg,image/webp'
              disabled={upload.isPending}
              onChange={(event) => {
                const file = event.target.files?.[0]
                if (file && paying) {
                  upload.mutate({ file, withdrawalId: paying.id })
                }
              }}
            />
            {isSafeAssetOrHttpUrl(proofUrl) && (
              <div className='flex items-start gap-2 pt-1'>
                <button
                  type='button'
                  className='cursor-zoom-in rounded-md border bg-white p-1 transition hover:opacity-80'
                  aria-label={t('Preview payment proof')}
                  onClick={() =>
                    setPreviewImage({
                      url: proofUrl.trim(),
                      title: t('Payment proof'),
                    })
                  }
                >
                  <img
                    src={proofUrl.trim()}
                    alt={t('Payment proof')}
                    className='h-20 w-20 rounded object-contain'
                  />
                </button>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  onClick={() => {
                    setProofUrl('')
                    if (proofFileRef.current) proofFileRef.current.value = ''
                  }}
                >
                  <X className='size-3.5' aria-hidden='true' />
                  {t('Clear')}
                </Button>
              </div>
            )}
            {paying?.account_type === 'alipay' && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Enter a transfer reference or upload a payment proof image.'
                )}
              </p>
            )}
          </div>
        </div>
      </Dialog>

      <ImagePreviewDialog
        open={previewImage !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open) setPreviewImage(null)
        }}
        src={previewImage?.url}
        title={previewImage?.title ?? t('Payment proof')}
        description={previewImage?.subtitle ?? ''}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </ContentSection>
  )
}
