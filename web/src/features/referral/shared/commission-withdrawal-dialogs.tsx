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
import { Upload, X } from 'lucide-react'
import type { RefObject } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ImagePreviewDialog } from '@/components/image-preview-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'
import { usdtNetworkLabel } from '@/lib/withdrawal-shared'

import {
  formatCommissionPayoutDisplay,
  type CommissionImagePreviewInfo,
  type CommissionWithdrawalRow,
} from './commission-withdrawal-helpers'

export type CommissionWithdrawalDialogsProps = {
  locale?: string
  approving: CommissionWithdrawalRow | null
  rejecting: CommissionWithdrawalRow | null
  paying: CommissionWithdrawalRow | null
  failing: CommissionWithdrawalRow | null
  previewImage: CommissionImagePreviewInfo | null
  approveNote: string
  rejectReason: string
  txId: string
  proof: string
  failReason: string
  proofFileRef: RefObject<HTMLInputElement | null>
  reviewPending: boolean
  payPending: boolean
  uploadPending: boolean
  payDisabled: boolean
  onApproveNoteChange: (value: string) => void
  onRejectReasonChange: (value: string) => void
  onTxIdChange: (value: string) => void
  onProofChange: (value: string) => void
  onFailReasonChange: (value: string) => void
  onCloseApproving: () => void
  onCloseRejecting: () => void
  onClosePaying: () => void
  onCloseFailing: () => void
  onClosePreview: () => void
  onPreviewImage: (info: CommissionImagePreviewInfo) => void
  onConfirmApprove: (row: CommissionWithdrawalRow) => void
  onConfirmReject: (row: CommissionWithdrawalRow) => void
  onConfirmPay: (row: CommissionWithdrawalRow) => void
  onConfirmFail: (row: CommissionWithdrawalRow) => void
  onUploadProof: (file: File, withdrawalId: number) => void
}

/** Displays the saved payout facts the operator must verify on the original chain. */
export function UsdtPayoutVerification(props: {
  network: string
  address: string
  payout: string
}) {
  const { t } = useTranslation()
  return (
    <section
      aria-label={t('USDT payout verification')}
      className='space-y-3 rounded-lg border p-3'
    >
      <dl className='grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm'>
        <dt className='text-muted-foreground'>{t('Network')}</dt>
        <dd>{usdtNetworkLabel(props.network.trim().toUpperCase()) || '—'}</dd>
        <dt className='text-muted-foreground'>{t('USDT address')}</dt>
        <dd className='font-mono text-xs break-all'>{props.address || '—'}</dd>
        <dt className='text-muted-foreground'>{t('Amount to pay')}</dt>
        <dd className='tabular-nums'>{props.payout || '—'}</dd>
      </dl>
      <p className='text-muted-foreground text-sm'>
        {t(
          "Before confirming payment, verify on the original network that the transfer used that network's designated USDT contract, paid the recipient address and exact net payout shown here, and succeeded with the required confirmations."
        )}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'A transaction with the same hash on another network does not prove this payout.'
        )}
      </p>
    </section>
  )
}

export function CommissionWithdrawalDialogs(
  props: CommissionWithdrawalDialogsProps
) {
  const { t } = useTranslation()
  const safePayingQrUrl = toSafeAssetOrHttpUrl(props.paying?.qr_image_url)
  const safeProofAssetUrl = props.proof
    .trim()
    .startsWith('/api/referral-assets/')
    ? toSafeAssetOrHttpUrl(props.proof)
    : null

  return (
    <>
      <Dialog
        open={props.approving !== null}
        onOpenChange={(open) => {
          if (!open) props.onCloseApproving()
        }}
        title={t('Approve withdrawal')}
        description={
          props.approving
            ? `${formatUserIdentity(props.approving.user_id, props.approving.username)} · ${formatCommissionPayoutDisplay(props.approving, props.locale)}`
            : ''
        }
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.reviewPending}
              onClick={props.onCloseApproving}
            >
              {t('Cancel')}
            </Button>
            <Button
              variant='brand'
              disabled={props.reviewPending}
              onClick={() =>
                props.approving && props.onConfirmApprove(props.approving)
              }
            >
              {t('Approve')}
            </Button>
          </>
        }
      >
        <div className='space-y-4'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Approve this withdrawal request? After approval, pay the user offline and mark it as paid.'
            )}
          </p>
          <div className='space-y-2'>
            <Label htmlFor='commission-approve-note'>
              {t('Note (optional)')}
            </Label>
            <Textarea
              id='commission-approve-note'
              rows={2}
              value={props.approveNote}
              onChange={(event) =>
                props.onApproveNoteChange(event.target.value)
              }
            />
          </div>
        </div>
      </Dialog>

      <Dialog
        open={props.rejecting !== null}
        onOpenChange={(open) => {
          if (!open) props.onCloseRejecting()
        }}
        title={t('Reject the withdrawal')}
        description={
          props.rejecting
            ? `${formatUserIdentity(props.rejecting.user_id, props.rejecting.username)} · ${formatCommissionPayoutDisplay(props.rejecting, props.locale)}`
            : ''
        }
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.reviewPending}
              onClick={props.onCloseRejecting}
            >
              {t('Cancel')}
            </Button>
            <Button
              variant='destructive'
              disabled={props.rejectReason.trim() === '' || props.reviewPending}
              onClick={() =>
                props.rejecting && props.onConfirmReject(props.rejecting)
              }
            >
              {t('Reject')}
            </Button>
          </>
        }
      >
        <div className='space-y-2'>
          <Label htmlFor='commission-reject-reason'>
            {t('Reason (required)')}
          </Label>
          <Textarea
            id='commission-reject-reason'
            rows={3}
            value={props.rejectReason}
            onChange={(event) => props.onRejectReasonChange(event.target.value)}
          />
        </div>
      </Dialog>

      <Dialog
        open={props.paying !== null}
        onOpenChange={(open) => {
          if (!open) props.onClosePaying()
        }}
        title={t('Mark as paid')}
        description={
          props.paying
            ? `${formatUserIdentity(props.paying.user_id, props.paying.username)} · ${formatCommissionPayoutDisplay(props.paying, props.locale)}`
            : ''
        }
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.payPending}
              onClick={props.onClosePaying}
            >
              {t('Cancel')}
            </Button>
            <Button
              variant='brand'
              disabled={props.payDisabled}
              onClick={() => props.paying && props.onConfirmPay(props.paying)}
            >
              {t('Confirm')}
            </Button>
          </>
        }
      >
        {props.paying && (
          <div className='space-y-4'>
            {props.paying.method === 'usdt' && (
              <UsdtPayoutVerification
                network={props.paying.network}
                address={props.paying.account_no}
                payout={formatCommissionPayoutDisplay(
                  props.paying,
                  props.locale
                )}
              />
            )}
            {props.paying.method === 'alipay' && (
              <div className='bg-muted/40 flex flex-wrap items-start justify-between gap-3 rounded-lg border p-3'>
                <div className='flex min-w-0 flex-1 flex-col gap-1 text-sm'>
                  <span className='text-muted-foreground text-xs'>
                    {t('Alipay payee details')}
                  </span>
                  {props.paying.account_name && (
                    <div className='font-medium'>
                      {props.paying.account_name}
                    </div>
                  )}
                  {props.paying.account_no && (
                    <div className='flex items-center gap-1'>
                      <span className='font-mono text-xs break-all'>
                        {props.paying.account_no}
                      </span>
                      <CopyButton
                        value={props.paying.account_no}
                        size='icon'
                        aria-label={t('Copy account')}
                      />
                    </div>
                  )}
                </div>
                {safePayingQrUrl && (
                  <button
                    type='button'
                    className='shrink-0 cursor-zoom-in rounded-md border bg-white p-1 transition hover:opacity-80'
                    aria-label={t('Preview payment QR code')}
                    onClick={() =>
                      props.onPreviewImage({
                        url: safePayingQrUrl,
                        title: t('Payment QR code'),
                        description: [
                          props.paying?.account_name,
                          props.paying?.account_no,
                        ]
                          .filter(Boolean)
                          .join(' · '),
                      })
                    }
                  >
                    <img
                      src={safePayingQrUrl}
                      alt={t('Payment QR code')}
                      className='h-28 w-28 object-contain'
                    />
                  </button>
                )}
              </div>
            )}
            {(props.paying.method === 'usdt' ||
              props.paying.method === 'alipay') && (
              <div className='space-y-2'>
                <Label htmlFor='commission-pay-tx'>
                  {props.paying.method === 'usdt'
                    ? t('Transaction hash')
                    : t('Transfer reference')}
                </Label>
                <Input
                  id='commission-pay-tx'
                  value={props.txId}
                  autoComplete='off'
                  onChange={(event) => props.onTxIdChange(event.target.value)}
                  required={props.paying.method === 'usdt'}
                />
              </div>
            )}
            <div className='space-y-2'>
              <Label htmlFor='commission-pay-proof'>{t('Proof note')}</Label>
              <div className='flex flex-wrap items-center gap-2'>
                <Input
                  id='commission-pay-proof'
                  className='min-w-0 flex-1'
                  value={props.proof}
                  autoComplete='off'
                  placeholder={t('Enter transfer note or upload proof image')}
                  onChange={(event) => props.onProofChange(event.target.value)}
                />
                <input
                  ref={props.proofFileRef}
                  type='file'
                  accept='image/png,image/jpeg,image/webp'
                  className='hidden'
                  onChange={(event) => {
                    const file = event.target.files?.[0]
                    if (file && props.paying) {
                      props.onUploadProof(file, props.paying.id)
                    }
                  }}
                />
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={props.uploadPending}
                  onClick={() => props.proofFileRef.current?.click()}
                >
                  <Upload className='size-3.5' aria-hidden='true' />
                  {t('Upload proof image')}
                </Button>
                {props.proof.trim().startsWith('/api/referral-assets/') && (
                  <Button
                    type='button'
                    size='sm'
                    variant='ghost'
                    onClick={() => {
                      props.onProofChange('')
                      if (props.proofFileRef.current) {
                        props.proofFileRef.current.value = ''
                      }
                    }}
                  >
                    <X className='size-3.5' aria-hidden='true' />
                    {t('Clear')}
                  </Button>
                )}
              </div>
              {safeProofAssetUrl && (
                <button
                  type='button'
                  className='mt-1 block w-fit cursor-zoom-in rounded-md border bg-white p-1 transition hover:opacity-80'
                  aria-label={t('Preview payment proof')}
                  onClick={() =>
                    props.paying &&
                    props.onPreviewImage({
                      url: safeProofAssetUrl,
                      title: t('Payment proof'),
                      description: formatUserIdentity(
                        props.paying.user_id,
                        props.paying.username
                      ),
                    })
                  }
                >
                  <img
                    src={safeProofAssetUrl}
                    alt={t('Payment proof')}
                    className='h-20 w-20 rounded object-contain'
                  />
                </button>
              )}
            </div>
          </div>
        )}
      </Dialog>

      <Dialog
        open={props.failing !== null}
        onOpenChange={(open) => {
          if (!open) props.onCloseFailing()
        }}
        title={t('Confirm failed payout')}
        description={
          props.failing
            ? `${formatUserIdentity(props.failing.user_id, props.failing.username)} · ${formatCommissionPayoutDisplay(props.failing, props.locale)}`
            : ''
        }
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.reviewPending}
              onClick={props.onCloseFailing}
            >
              {t('Cancel')}
            </Button>
            <Button
              variant='destructive'
              disabled={props.failReason.trim() === '' || props.reviewPending}
              onClick={() =>
                props.failing && props.onConfirmFail(props.failing)
              }
            >
              {t('Confirm failed payout')}
            </Button>
          </>
        }
      >
        <div className='space-y-4'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Record the failed payout reference so the withdrawal can be returned to the user.'
            )}
          </p>
          <div className='space-y-2'>
            <Label htmlFor='commission-fail-reason'>
              {t('Failed payout reference')}
            </Label>
            <Textarea
              id='commission-fail-reason'
              rows={3}
              value={props.failReason}
              onChange={(event) => props.onFailReasonChange(event.target.value)}
            />
          </div>
        </div>
      </Dialog>

      <ImagePreviewDialog
        open={props.previewImage !== null}
        onOpenChange={(open) => {
          if (!open) props.onClosePreview()
        }}
        src={props.previewImage?.url}
        title={props.previewImage?.title ?? ''}
        description={props.previewImage?.description ?? ''}
      />
    </>
  )
}
