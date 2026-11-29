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
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Badge } from '@/components/ui/badge'
import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'
import { usdtNetworkLabel } from '@/lib/withdrawal-shared'

import {
  commissionWithdrawalMethodLabel,
  type CommissionImagePreviewInfo,
  type CommissionWithdrawalRow,
} from './commission-withdrawal-helpers'

export function CommissionWithdrawalPayeeCell(props: {
  row: Pick<
    CommissionWithdrawalRow,
    'method' | 'network' | 'account_no' | 'account_name' | 'qr_image_url'
  >
  onPreviewImage: (info: CommissionImagePreviewInfo) => void
}) {
  const { t } = useTranslation()
  const row = props.row
  if (row.method === 'usdt') {
    return (
      <div className='flex flex-col gap-1'>
        <div className='flex flex-wrap items-center gap-1.5'>
          <span className='font-medium'>
            {t(commissionWithdrawalMethodLabel(row.method))}
          </span>
          {row.network && (
            <Badge variant='secondary'>{usdtNetworkLabel(row.network)}</Badge>
          )}
        </div>
        {row.account_no && (
          <div className='flex items-center gap-1'>
            <span className='font-mono text-xs break-all'>
              {row.account_no}
            </span>
            <CopyButton
              value={row.account_no}
              size='icon'
              aria-label={t('Copy address')}
            />
          </div>
        )}
      </div>
    )
  }
  if (row.method === 'balance') {
    return <span>{t('Account balance')}</span>
  }
  const safeQrUrl = toSafeAssetOrHttpUrl(row.qr_image_url)
  return (
    <div className='flex items-center gap-2'>
      {safeQrUrl && (
        <button
          type='button'
          className='shrink-0 cursor-zoom-in rounded-md border bg-white p-0.5 transition hover:opacity-80'
          aria-label={t('Preview payment QR code')}
          onClick={() =>
            props.onPreviewImage({
              url: safeQrUrl,
              title: t('Payment QR code'),
              description: [row.account_name, row.account_no]
                .filter(Boolean)
                .join(' · '),
            })
          }
        >
          <img
            src={safeQrUrl}
            alt={t('Payment QR code')}
            className='h-14 w-14 rounded object-contain'
          />
        </button>
      )}
      <div className='flex min-w-0 flex-col gap-0.5'>
        <span className='font-medium'>
          {t(commissionWithdrawalMethodLabel(row.method))}
        </span>
        {row.account_name && (
          <span className='text-sm font-medium'>{row.account_name}</span>
        )}
        {row.account_no && (
          <div className='flex items-center gap-1'>
            <span className='text-muted-foreground font-mono text-xs break-all'>
              {row.account_no}
            </span>
            <CopyButton
              value={row.account_no}
              size='icon'
              aria-label={t('Copy account')}
            />
          </div>
        )}
      </div>
    </div>
  )
}
