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

import { sceneBusinessLabels } from '@/features/payment-admin/scenes/schema'
import { WithdrawalCancellation } from '@/features/referral/shared/withdrawal-cancellation'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'

import type { OrderTrace } from '../api'
import {
  traceLabelKey,
  paymentProviderLabel,
  unifiedOrderLabelKey,
} from '../trace-labels'

export function OrderDetailSummary(props: { detail: OrderTrace }) {
  const { t } = useTranslation()
  const order = props.detail.order
  const payable = order.has_ext
    ? `${order.pay_amount} ${order.pay_currency} / ${order.paid_amount} ${order.paid_currency}`
    : t('Missing order details')
  let businessLabel = t(unifiedOrderLabelKey(order.order_type))
  if (order.business === 'owner_margin_topup') {
    businessLabel = t('Owner margin top-up')
  }
  return (
    <>
      <dl className='grid grid-cols-1 gap-3 text-sm break-words sm:grid-cols-3'>
        {[
          [t('User'), formatUserIdentity(order.user_id, order.username)],
          [
            t('Site'),
            `${order.site_name || t('Unknown site')} · ${order.site_id ?? '-'}`,
          ],
          [t('Status'), t(traceLabelKey(order.status))],
          [t('Provider'), paymentProviderLabel(t, order.payment_provider)],
          [t('Business'), businessLabel],
          [t('Original order'), order.original_trade_no || '-'],
          [
            t('Payment scene'),
            order.payment_scene
              ? (() => {
                  const rawName = order.payment_scene_name?.trim()
                  const labelKey =
                    (rawName && sceneBusinessLabels[rawName]) ||
                    rawName ||
                    sceneBusinessLabels[order.payment_scene] ||
                    order.payment_scene
                  return `${t(labelKey)} (${order.payment_scene}) · v${order.payment_scene_version}`
                })()
              : '-',
          ],
          [
            t('Payable / paid'),
            props.detail.cancellation && order.paid_currency
              ? `${order.paid_amount} ${order.paid_currency}`
              : payable,
          ],
          [
            t('Order bonus snapshot'),
            order.has_ext ? `${order.bonus_usd} USD` : '-',
          ],
          [t('Created at'), formatTimestamp(order.create_time)],
          [
            t('Completed at'),
            order.complete_time > 0
              ? formatTimestamp(order.complete_time)
              : '-',
          ],
        ].map(([label, value]) => (
          <div key={label}>
            <dt className='text-muted-foreground'>{label}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
      {props.detail.cancellation && (
        <WithdrawalCancellation state={props.detail.cancellation} />
      )}
      {order.paid_tx_hash && (
        <p className='text-sm break-all'>
          {t('Payment proof')}: {order.paid_tx_hash}
        </p>
      )}
    </>
  )
}
