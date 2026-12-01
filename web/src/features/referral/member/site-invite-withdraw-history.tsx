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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { ImagePreviewDialog } from '@/components/image-preview-dialog'
import { financialDisplayText } from '@/lib/finance-display'
import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'

import { WithdrawalCancellation } from '../shared/withdrawal-cancellation'
import {
  siteInviteMethodLabel,
  siteInviteStatusLabel,
  type SiteInviteWithdrawal,
} from './site-invite-withdraw-api'

export function SiteInviteWithdrawHistory(props: {
  rows: SiteInviteWithdrawal[]
  siteId: number
  legacyMode: boolean
  cancelPending: boolean
  onCancel: (id: number) => void
}) {
  const { t } = useTranslation()
  const [previewProofUrl, setPreviewProofUrl] = useState<string | null>(null)

  const filteredRows =
    props.legacyMode && props.siteId > 0
      ? props.rows.filter((row) => (row.site_id ?? 0) === props.siteId)
      : props.rows

  const renderProofNote = (
    proofNote: string,
    safeProofUrl: string | null,
    isProofImage: boolean
  ) => {
    if (proofNote === '') return null
    if (isProofImage && safeProofUrl) {
      return (
        <button
          type='button'
          className='inline-flex cursor-zoom-in items-center gap-1.5 rounded-md border bg-white p-1 text-xs transition hover:opacity-80'
          aria-label={t('Preview payment proof')}
          onClick={() => setPreviewProofUrl(safeProofUrl)}
        >
          <img
            src={safeProofUrl}
            alt={t('Payment proof')}
            className='h-10 w-10 rounded object-contain'
          />
          <span className='text-foreground pr-1'>{t('Payment proof')}</span>
        </button>
      )
    }
    if (safeProofUrl) {
      return (
        <a
          href={safeProofUrl}
          target='_blank'
          rel='noopener noreferrer'
          className='text-primary break-all underline'
        >
          {t('Payment proof')}
        </a>
      )
    }
    return (
      <span className='text-muted-foreground break-words'>
        {t('Payment proof')}: {proofNote}
      </span>
    )
  }

  return (
    <>
      <ul className='flex flex-col gap-2'>
        {filteredRows.map((row) => {
          const txId = row.tx_id?.trim() ?? ''
          const proofNote = row.proof_note?.trim() ?? ''
          const safeProofUrl = toSafeAssetOrHttpUrl(proofNote)
          const isProofImage = Boolean(
            safeProofUrl && safeProofUrl.startsWith('/api/referral-assets/')
          )
          const showPayoutProof =
            row.status === 'paid' && (txId !== '' || proofNote !== '')
          return (
            <li
              key={row.id}
              className='flex flex-col gap-1.5 text-sm tabular-nums'
            >
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <span>
                  {props.legacyMode && Boolean(row.site_id) && (
                    <>
                      {t('Site')} #{row.site_id} ·{' '}
                    </>
                  )}
                  {row.amount_usd} USD · {t(siteInviteMethodLabel(row.method))}
                  {row.method === 'alipay' &&
                    (row.account_name || row.account_no) &&
                    ` (${[row.account_name, row.account_no].filter(Boolean).join(' · ')})`}
                  {' · '}
                  {t(siteInviteStatusLabel(row.status))}
                  {row.payout_amount !== '' &&
                    ` · ${row.payout_amount} ${row.payout_currency}`}
                  {financialDisplayText(row.reject_reason) &&
                    ` · ${row.reject_reason}`}
                </span>
                <WithdrawalCancellation
                  state={row}
                  busy={props.cancelPending}
                  onCancel={() => props.onCancel(row.id)}
                />
              </div>
              {showPayoutProof && (
                <div className='flex flex-wrap items-center gap-2 text-xs'>
                  {txId !== '' && (
                    <div className='text-muted-foreground flex items-center gap-1'>
                      <span>
                        {row.method === 'usdt'
                          ? t('Transaction hash')
                          : t('Transfer reference')}
                        :
                      </span>
                      <code className='text-foreground font-mono break-all'>
                        {txId}
                      </code>
                      <CopyButton
                        value={txId}
                        size='icon'
                        aria-label={t('Copy')}
                      />
                    </div>
                  )}
                  {renderProofNote(proofNote, safeProofUrl, isProofImage)}
                </div>
              )}
            </li>
          )
        })}
      </ul>
      <ImagePreviewDialog
        open={previewProofUrl !== null}
        onOpenChange={(open) => {
          if (!open) setPreviewProofUrl(null)
        }}
        src={previewProofUrl}
        title={t('Payment proof')}
      />
    </>
  )
}
