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
import { ExternalLink } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button, buttonVariants } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'

import { payWithEpay } from '../api-pay'
import { formatCountdown } from '../lib/countdown'
import { detectPayDevice } from '../lib/device'
import { creditedUsdAmount, formatUsd } from '../lib/money'
import {
  directQrCode,
  mobileTarget,
  qrContent,
  safePaymentLink,
  safeSubmitForm,
  submitPaymentForm,
} from '../lib/payment-links'
import type { AdtyTopupBusiness } from '../types'
import { usePaymentOrderLifecycle } from '../use-payment-order-lifecycle'
import { PaymentMethodIcon } from './payment-logos'
import { PaymentOrderStatusViews } from './payment-order-status-views'

type EpayPayDialogProps = {
  gatewayReturn?: boolean
  business?: AdtyTopupBusiness
  paymentScene?: string
  method: string
  /** Channel picked on the wallet; failures do not switch to another one. */
  channelId?: number
  amount: number
  expectedBonusRate?: string
  tradeNo?: string
  onClose: () => void
  onSettled: () => Promise<void> | void
  /** Injected in tests; defaults to the browser. */
  device?: 'pc' | 'mobile'
  navigate?: (url: string) => void
}

/** Alipay / WeChat payment: QR code on desktop, jump to the app on phones. */
export function EpayPayDialog(props: EpayPayDialogProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const device = props.device ?? detectPayDevice()
  const jumpedRef = useRef('')

  const lifecycle = usePaymentOrderLifecycle({
    tradeNo: props.tradeNo,
    createOrder: () =>
      payWithEpay(
        props.amount,
        props.method,
        props.channelId,
        device,
        props.paymentScene,
        props.business,
        props.expectedBonusRate
      ),
    onClose: props.onClose,
    onSettled: props.onSettled,
    refetchOnVisible: true,
  })

  const { ext, status, expired, isActivePending, now } = lifecycle

  const navigate = props.navigate
  useEffect(() => {
    if (
      device !== 'mobile' ||
      props.gatewayReturn ||
      !ext ||
      status !== 'pending' ||
      expired ||
      jumpedRef.current === ext.trade_no
    ) {
      return
    }
    const postForm = safeSubmitForm(ext)
    if (postForm && !directQrCode(ext)) {
      jumpedRef.current = ext.trade_no
      if (navigate) {
        navigate(postForm.action)
        return
      }
      submitPaymentForm(postForm, '_self')
      return
    }
    const target = mobileTarget(ext)
    if (!target) {
      return
    }
    jumpedRef.current = ext.trade_no
    if (navigate) {
      navigate(target)
      return
    }
    window.location.assign(target)
  }, [device, ext, status, expired, navigate, props.gatewayReturn])

  const appName = props.method === 'wxpay' ? t('WeChat') : t('Alipay')
  const directQr = ext ? directQrCode(ext) : ''
  const payLink = ext ? safePaymentLink(ext) : ''
  const submitForm = ext ? safeSubmitForm(ext) : null
  const qr = ext ? qrContent(ext) : ''
  const target = ext ? mobileTarget(ext) : ''
  const hasRawPaymentLink = Boolean(
    ext?.qr_code?.trim() ||
    ext?.pay_url?.trim() ||
    ext?.url_scheme?.trim() ||
    ext?.submit_form?.action?.trim()
  )
  const hasSafePaymentAction = Boolean(
    directQr || payLink || submitForm || qr || target
  )
  const desktopOpenLinkMode =
    device === 'pc' && !directQr && Boolean(submitForm || payLink)
  const mobileHasTarget = Boolean(target || (!directQr && submitForm))
  const checkoutUnavailable = Boolean(
    ext && isActivePending && !hasRawPaymentLink
  )
  const unsafeLink = Boolean(
    ext && isActivePending && hasRawPaymentLink && !hasSafePaymentAction
  )

  const openMobilePaymentApp = () => {
    if (submitForm && !directQr) {
      if (navigate) {
        navigate(submitForm.action)
        return
      }
      submitPaymentForm(submitForm, '_self')
      return
    }
    if (!target) return
    if (navigate) {
      navigate(target)
      return
    }
    window.location.assign(target)
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={
        <span className='inline-flex items-center gap-2.5'>
          <PaymentMethodIcon
            method={props.method === 'wxpay' ? 'wxpay' : 'alipay'}
            className='size-6'
          />
          <span>
            {props.method === 'wxpay'
              ? t('Pay with WeChat Pay')
              : t('Pay with Alipay')}
          </span>
        </span>
      }
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        isActivePending ? (
          <>
            <Button
              type='button'
              variant='outline'
              disabled={lifecycle.isCanceling || lifecycle.isCreating}
              onClick={() => void lifecycle.cancelOrder()}
            >
              {t('Cancel order')}
            </Button>
            <Button type='button' variant='ghost' onClick={props.onClose}>
              {t('Close')}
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
        <p className='text-sm break-all'>
          {t('Order number')} · {lifecycle.tradeNo}
        </p>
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
      {unsafeLink && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'The payment link is not safe to open. Choose another payment method.'
            )}
          </AlertDescription>
        </Alert>
      )}
      {checkoutUnavailable && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'This payment channel or payment link is currently unavailable. Please cancel this order and choose another payment method to place a new order.'
            )}
          </AlertDescription>
        </Alert>
      )}
      {ext && isActivePending && (
        <div className='flex flex-col items-center gap-3'>
          <p className='text-2xl font-semibold' data-testid='epay-amount'>
            {formatUsd(
              Number(ext.face_usd) > 0 ? Number(ext.face_usd) : props.amount,
              locale
            )}
          </p>
          <p className='text-muted-foreground text-sm'>
            {t('You get ${{amount}}', {
              amount: creditedUsdAmount(ext),
            })}
          </p>
          <p className='text-muted-foreground text-center text-xs'>
            {t(
              'Account credit is denominated in USD; the payment gateway charges in local settlement currency.'
            )}
          </p>
          {desktopOpenLinkMode && (
            <div className='flex flex-col items-center gap-2'>
              {submitForm ? (
                <Button
                  type='button'
                  variant='brand'
                  onClick={() => submitPaymentForm(submitForm, '_blank')}
                >
                  <ExternalLink className='size-4' aria-hidden='true' />
                  {t('Open payment page')}
                </Button>
              ) : (
                <a
                  className={buttonVariants({ variant: 'brand' })}
                  href={payLink}
                  target='_blank'
                  rel='noopener noreferrer'
                >
                  <ExternalLink className='size-4' aria-hidden='true' />
                  {t('Open payment page')}
                </a>
              )}
              <p className='text-muted-foreground text-center text-xs'>
                {t(
                  'Complete payment in the newly opened page, then return here.'
                )}
              </p>
            </div>
          )}
          {!desktopOpenLinkMode &&
            (device === 'pc' || !mobileHasTarget) &&
            qr && (
              <>
                <div
                  className='rounded-lg bg-white p-3'
                  data-testid='epay-qr'
                  data-value={qr}
                >
                  <QRCodeSVG value={qr} size={200} />
                </div>
                <p className='text-sm'>
                  {t('Scan with {{app}}', { app: appName })}
                </p>
              </>
            )}
          {device === 'mobile' && mobileHasTarget && (
            <div className='flex flex-col items-center gap-2'>
              <p className='text-center text-sm'>
                {props.gatewayReturn
                  ? t('Returned from payment page. Checking order status...')
                  : t('Opening {{app}}... Come back here after paying.', {
                      app: appName,
                    })}
              </p>
              <Button
                type='button'
                variant='brand'
                onClick={openMobilePaymentApp}
              >
                <ExternalLink className='size-4' aria-hidden='true' />
                {t('Open payment app')}
              </Button>
            </div>
          )}
          <p className='text-sm'>
            {t('Time left')}:{' '}
            <span className='font-mono font-semibold'>
              {formatCountdown(ext.expire_at, now)}
            </span>
          </p>
        </div>
      )}
    </Dialog>
  )
}
