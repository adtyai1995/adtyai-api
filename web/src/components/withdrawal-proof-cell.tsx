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

import { cn } from '@/lib/utils'

import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'

export function WithdrawalQrThumbnail(props: {
  url: string | null | undefined
  onPreview: (safeUrl: string) => void
  sizeClassName?: string
  ariaLabel?: string
  alt?: string
}) {
  const { t } = useTranslation()
  const safeUrl = toSafeAssetOrHttpUrl(props.url)
  if (!safeUrl) return null
  return (
    <button
      type='button'
      onClick={() => props.onPreview(safeUrl)}
      aria-label={props.ariaLabel ?? t('Preview payment QR code')}
      className='shrink-0 cursor-zoom-in rounded-md border bg-white p-0.5 transition hover:opacity-80'
    >
      <img
        src={safeUrl}
        alt={props.alt ?? t('Payment QR code')}
        className={cn(
          'rounded object-contain',
          props.sizeClassName ?? 'h-12 w-12'
        )}
      />
    </button>
  )
}

export function WithdrawalProofTrigger(props: {
  url: string | null | undefined
  onPreview: (safeUrl: string) => void
  label?: string
  className?: string
}) {
  const { t } = useTranslation()
  const safeUrl = toSafeAssetOrHttpUrl(props.url)
  if (!safeUrl) return null
  return (
    <button
      type='button'
      onClick={() => props.onPreview(safeUrl)}
      aria-label={t('Preview payment proof')}
      className={cn(
        'inline-flex cursor-zoom-in items-center gap-1.5 rounded-md border bg-white p-1 text-xs transition hover:opacity-80',
        props.className
      )}
    >
      <img
        src={safeUrl}
        alt={t('Payment proof')}
        className='h-10 w-10 rounded object-contain'
      />
      <span className='text-foreground pr-1'>
        {props.label ?? t('Payment proof')}
      </span>
    </button>
  )
}
