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

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  creditedUsdAmount,
  giftFulfillmentStatusLabelKey,
  isGiftBonusWithheld,
} from '../lib/money'
import type { AdtyOrderExt, AdtyOrderStatus } from '../types'

type PaymentOrderStatusViewsProps = {
  ext: AdtyOrderExt | null | undefined
  status: AdtyOrderStatus | undefined
  expired: boolean
  isResuming?: boolean
  isQueryError: boolean
  queryError: unknown
  onRetry: () => Promise<unknown> | void
}

/** Shared loading, query-error retry, and terminal status views for payment dialogs. */
export function PaymentOrderStatusViews(props: PaymentOrderStatusViewsProps) {
  const { t } = useTranslation()
  const ext = props.ext
  const status = props.status

  return (
    <>
      {!ext && !props.isQueryError && (
        <p className='text-muted-foreground text-sm'>
          {props.isResuming
            ? t('Loading order...')
            : t('Creating the order...')}
        </p>
      )}
      {props.isQueryError && (
        <Alert variant='destructive'>
          <AlertDescription className='flex flex-wrap items-center justify-between gap-2'>
            <span>
              {getServerErrorMessage(
                props.queryError,
                t('Failed to load order status.')
              )}
            </span>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => void props.onRetry()}
            >
              {t('Retry')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {ext && status === 'success' && (
        <div className='space-y-1 text-center' role='status'>
          <p className='text-success text-lg font-semibold'>
            {t('Credited ${{amount}}', {
              amount: creditedUsdAmount(ext),
            })}
          </p>
          {isGiftBonusWithheld(ext.gift_fulfillment_status) && (
            <p className='text-muted-foreground text-xs'>
              {t(
                giftFulfillmentStatusLabelKey(ext.gift_fulfillment_status) ?? ''
              )}
            </p>
          )}
        </div>
      )}
      {ext && props.expired && status !== 'success' && (
        <p className='text-destructive text-center' role='status'>
          {t('This order has expired. Please create a new one.')}
        </p>
      )}
      {ext && status === 'canceled' && (
        <p className='text-muted-foreground text-center' role='status'>
          {t('This order was canceled.')}
        </p>
      )}
      {ext && status === 'failed' && (
        <p className='text-destructive text-center' role='status'>
          {t('This payment failed. Please create a new order.')}
        </p>
      )}
      {ext && (status === 'refunded' || status === 'closed') && (
        <p className='text-muted-foreground text-center' role='status'>
          {t('Order closed')}
        </p>
      )}
      {ext && status === 'replaced' && (
        <p className='text-muted-foreground text-center' role='status'>
          {t('This order was replaced by a newer order.')}
        </p>
      )}
    </>
  )
}
