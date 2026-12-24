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
import { useMutation } from '@tanstack/react-query'
import { Clock } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsdUnits, parseUsdUnitsOrZero } from '@/lib/money-bigint'

import { cancelAdtyOrder } from '../api'
import { useNowSeconds } from '../lib/countdown'
import { methodLabel } from '../lib/methods'
import type { AdtyOrder } from '../types'

type AdtyPendingBannerProps = {
  order?: AdtyOrder | null
  orders?: AdtyOrder[]
  onResume: (order: AdtyOrder) => void
  onOrderChanged?: () => void
}

/** Transfers awaiting confirmation are pending, but no longer payable. */
export function AdtyPendingBanner(props: AdtyPendingBannerProps) {
  const { t } = useTranslation()
  const cancel = useMutation({
    mutationFn: (tradeNo: string) => cancelAdtyOrder(tradeNo),
    onSuccess: () => {
      toast.success(t('Order canceled'))
      props.onOrderChanged?.()
    },
    onError: (error) => handleServerError(error),
  })

  const rawOrders = props.orders ?? (props.order ? [props.order] : [])
  const nowSec = useNowSeconds(rawOrders.length > 0)
  const list = rawOrders.filter(
    (item): item is AdtyOrder & { ext: NonNullable<AdtyOrder['ext']> } =>
      Boolean(
        item?.ext &&
        item.status === 'pending' &&
        (!item.ext.expire_at || item.ext.expire_at > nowSec)
      )
  )
  if (list.length === 0) return null

  const payableCount = list.filter((order) => !order.confirming).length
  const title =
    payableCount === 0
      ? t('Transfer detected. Waiting for confirmation.')
      : payableCount === 1
        ? t('You have an order waiting for payment')
        : t('You have {{count}} orders waiting for payment', {
            count: payableCount,
          })

  return (
    <Alert>
      <Clock aria-hidden='true' />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription className='mt-2 flex flex-col gap-2'>
        {list.map((order) => (
          <div
            key={order.trade_no}
            className='flex flex-wrap items-center justify-between gap-2 border-t pt-2 first:border-t-0 first:pt-0'
          >
            <span className='text-sm'>
              {t('{{method}}, ${{amount}}, order {{tradeNo}}', {
                method:
                  order.ext.method_label ||
                  t(methodLabel(order.payment_method)),
                amount: formatUsdUnits(
                  parseUsdUnitsOrZero(order.ext.face_usd),
                  {
                    minFractionDigits: 2,
                  }
                ),
                tradeNo: order.trade_no,
              })}
            </span>
            <div className='flex flex-wrap items-center gap-2'>
              {order.confirming ? (
                <>
                  {payableCount > 0 && t('Waiting for on-chain confirmation')}
                  {props.onOrderChanged && (
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={props.onOrderChanged}
                    >
                      {t('Refresh')}
                    </Button>
                  )}
                </>
              ) : (
                <>
                  <Button
                    size='sm'
                    disabled={cancel.isPending}
                    onClick={() => props.onResume(order)}
                  >
                    {t('Continue payment')}
                  </Button>
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={cancel.isPending}
                    onClick={() => cancel.mutate(order.trade_no)}
                  >
                    {t('Cancel order')}
                  </Button>
                </>
              )}
            </div>
          </div>
        ))}
      </AlertDescription>
    </Alert>
  )
}
