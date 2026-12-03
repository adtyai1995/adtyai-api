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
import { QRCodeSVG } from 'qrcode.react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { payWithBEpusdt } from '../api-pay'
import { formatCountdown } from '../lib/countdown'
import { CHAIN_NAMES } from '../lib/methods'
import { creditedUsdAmount } from '../lib/money'
import type { AdtyTopupBusiness } from '../types'
import { usePaymentOrderLifecycle } from '../use-payment-order-lifecycle'
import { ChainIcon } from './chain-icons'
import { UsdtChainLogo } from './payment-logos'
import { PaymentOrderStatusViews } from './payment-order-status-views'

type UsdtPayDialogProps = {
  business?: AdtyTopupBusiness
  paymentScene?: string
  chain: string
  amount: number
  expectedBonusRate?: string
  /** Resume this order instead of creating a new one. */
  tradeNo?: string
  onClose: () => void
  onSettled: () => Promise<void> | void
  /** Goes back to the recharge card so the user can pick another chain. */
  onChangeChain: () => void
}

/** In-site USDT payment: address QR code, amount, countdown and polling. */
export function UsdtPayDialog(props: UsdtPayDialogProps) {
  const { t } = useTranslation()
  const [notice, setNotice] = useState('')

  const lifecycle = usePaymentOrderLifecycle({
    tradeNo: props.tradeNo,
    createOrder: () =>
      payWithBEpusdt(
        props.amount,
        props.chain,
        props.paymentScene,
        props.business,
        props.expectedBonusRate
      ),
    onClose: props.onClose,
    onSettled: props.onSettled,
  })

  const { ext, status, expired, isActivePending, now } = lifecycle

  const handleCancel = (thenChangeChain: boolean) =>
    lifecycle.cancelOrder({
      onSuccess: () => {
        if (thenChangeChain) {
          setNotice(t('Do not send anything to the old address.'))
          props.onChangeChain()
          return
        }
        props.onClose()
      },
      onError: (error) => {
        setNotice(
          getServerErrorMessage(
            error,
            t('Unable to cancel this order right now. Please try again.')
          )
        )
      },
    })

  const chainName = CHAIN_NAMES[props.chain] ?? props.chain
  const payAddress = ext?.pay_address?.trim() ?? ''
  const hasPayAddress = Boolean(payAddress)

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={
        <span className='inline-flex items-center gap-2.5'>
          <UsdtChainLogo chain={props.chain} className='size-6' />
          <span>{t('Pay with USDT')}</span>
        </span>
      }
      description={t('Only send USDT on the {{chain}} network.', {
        chain: chainName,
      })}
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        isActivePending ? (
          <>
            <Button
              type='button'
              variant='outline'
              disabled={lifecycle.isCanceling}
              onClick={() => void handleCancel(true)}
            >
              {t('Change network')}
            </Button>
            <Button
              type='button'
              variant='ghost'
              disabled={lifecycle.isCanceling}
              onClick={() => void handleCancel(false)}
            >
              {t('Cancel order')}
            </Button>
          </>
        ) : (
          <Button type='button' onClick={props.onClose}>
            {t('Close')}
          </Button>
        )
      }
    >
      {lifecycle.tradeNo && (
        <div className='bg-muted/40 flex items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 text-xs'>
          <span className='text-muted-foreground break-all'>
            {t('Order number')} ·{' '}
            <span className='text-foreground font-mono'>
              {lifecycle.tradeNo}
            </span>
          </span>
          <CopyButton
            value={lifecycle.tradeNo}
            aria-label={t('Copy order number')}
          />
        </div>
      )}
      {lifecycle.order?.confirming && (
        <Alert>
          <AlertDescription>
            {t('Transfer detected. Waiting for confirmation.')}
          </AlertDescription>
        </Alert>
      )}
      {notice && (
        <Alert>
          <AlertDescription>{notice}</AlertDescription>
        </Alert>
      )}
      <PaymentOrderStatusViews
        ext={ext}
        status={status}
        expired={expired}
        isResuming={lifecycle.isResuming}
        isQueryError={lifecycle.isQueryError}
        queryError={lifecycle.queryError}
        onRetry={lifecycle.refetchOrder}
      />
      {ext && isActivePending && !hasPayAddress && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'This USDT payment channel or receiving address is currently unavailable. Please cancel this order and create a new one.'
            )}
          </AlertDescription>
        </Alert>
      )}
      {ext && isActivePending && hasPayAddress && (
        <div className='flex flex-col items-center gap-4'>
          <div className='bg-muted/50 inline-flex items-center gap-2.5 rounded-full border px-3.5 py-1.5 text-sm font-medium'>
            <ChainIcon method={props.chain} className='size-6' />
            <span>USDT · {chainName}</span>
          </div>
          <div className='rounded-lg bg-white p-3'>
            <QRCodeSVG value={payAddress} size={180} />
          </div>
          <div className='w-full space-y-1'>
            <p className='text-muted-foreground text-xs'>
              {t('Receiving address')}
            </p>
            <div className='bg-muted flex items-center justify-between gap-2 rounded-md p-2'>
              <code
                className='font-mono text-xs break-all'
                data-testid='usdt-address'
              >
                {payAddress}
              </code>
              <CopyButton value={payAddress} aria-label={t('Copy address')} />
            </div>
          </div>
          <div className='w-full space-y-1'>
            <p className='text-muted-foreground text-xs'>
              {t('Amount to send')}
            </p>
            <div className='bg-muted flex items-center justify-between gap-2 rounded-md p-2'>
              <code
                className='font-mono text-base font-semibold'
                data-testid='usdt-amount'
              >
                {ext.pay_amount} USDT
              </code>
              <CopyButton
                value={ext.pay_amount}
                aria-label={t('Copy amount')}
              />
            </div>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Send the exact amount shown above; concurrent orders may adjust the decimal slightly for matching.'
              )}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t('You get ${{amount}}', {
                amount: creditedUsdAmount(ext),
              })}
            </p>
          </div>
          <p className='text-sm'>
            {t('Time left')}:{' '}
            <span
              className='font-mono font-semibold'
              data-testid='usdt-countdown'
            >
              {formatCountdown(ext.expire_at, now)}
            </span>
          </p>
          <Alert variant='destructive'>
            <AlertDescription>
              {t(
                'Only the {{chain}} network is accepted. Transfers on other networks cannot be recovered.',
                {
                  chain: chainName,
                }
              )}
            </AlertDescription>
          </Alert>
        </div>
      )}
    </Dialog>
  )
}
