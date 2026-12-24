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
import { Loader2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  adtyTopupQueryKeys,
  getAdtyTopupInfo,
  quoteAdtyTopup,
} from '@/features/wallet/adty/api'
import { PaymentMethodButtons } from '@/features/wallet/adty/components/payment-method-buttons'
import { updateServerClockFromResponseHeaders } from '@/features/wallet/adty/lib/countdown'
import { detectPayDevice } from '@/features/wallet/adty/lib/device'
import { paymentMethodKey } from '@/features/wallet/adty/lib/methods'
import { formatPaymentAmount } from '@/features/wallet/adty/lib/money'
import type { AdtyOrderExt } from '@/features/wallet/adty/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { createIdempotencyKey } from '@/lib/idempotency'
import { formatFixedPayAmount, formatUsd } from '@/lib/money-bigint'
import {
  createServerError,
  getServerErrorMessage,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  canResumeTeamOrder,
  type TeamActionRunner,
  type TeamMine,
  type TeamTopupRow,
} from './team-types'

type TeamTopupSectionProps = {
  team: TeamMine
  pending: boolean
  pendingOrdersError: boolean
  onRetryPendingOrders: () => Promise<unknown> | void
  activePendingOrders: TeamTopupRow[]
  onRun: TeamActionRunner
  onCheckoutCreated: (order: AdtyOrderExt) => void
  onResumeOrder: (order: TeamTopupRow) => void
  onCancelOrder: (tradeNo: string) => void
}

/** Team shared-balance recharge form, live quote summary, and active pending order actions. */
export function TeamTopupSection(props: TeamTopupSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [sceneKey, setSceneKey] = useState('')
  const [topupAmount, setTopupAmount] = useState('')
  const [topupMethodKey, setTopupMethodKey] = useState<string | null>(null)
  const attempt = useRef({ body: '', key: '' })

  const topupInfo = useAuthQuery({
    queryKey: [...adtyTopupQueryKeys.info, 'team_topup', props.team.team_id],
    queryFn: () => getAdtyTopupInfo('team_topup', props.team.team_id),
  })

  const scenes = topupInfo.data?.scenes ?? []
  const scene = scenes.find((item) => item.key === sceneKey) ?? scenes[0]
  const topupMethods = (scene?.methods ?? []).filter(
    (method) => method.kind === 'epay' || method.kind === 'usdt'
  )
  const topupMethod =
    topupMethods.find(
      (method) => paymentMethodKey(method) === topupMethodKey
    ) ?? null

  const parsedTopupAmount =
    topupAmount.trim() === '' ? Number.NaN : Number(topupAmount.trim())
  const minTeamTopup = Math.max(
    topupInfo.data?.min_topup ?? 1,
    Number(scene?.min_usd ?? 0)
  )
  const maxTeamTopup = Number(scene?.max_usd ?? 0)
  const validTopupAmount =
    Number.isSafeInteger(parsedTopupAmount) &&
    parsedTopupAmount > 0 &&
    parsedTopupAmount >= minTeamTopup &&
    (maxTeamTopup <= 0 || parsedTopupAmount <= maxTeamTopup)

  let topupAmountError = ''
  if (topupAmount.trim() !== '' && !validTopupAmount) {
    if (
      !Number.isFinite(parsedTopupAmount) ||
      !Number.isInteger(parsedTopupAmount)
    ) {
      topupAmountError = t('Enter a whole number in USD')
    } else if (parsedTopupAmount < minTeamTopup) {
      topupAmountError = t('At least ${{amount}}', { amount: minTeamTopup })
    } else if (maxTeamTopup > 0 && parsedTopupAmount > maxTeamTopup) {
      topupAmountError = t('At most ${{amount}}', { amount: maxTeamTopup })
    } else {
      topupAmountError = t('Enter a valid amount')
    }
  }

  const teamQuoteQuery = useAuthQuery({
    queryKey: [
      'adty-topup',
      'quote',
      'team_topup',
      props.team.team_id,
      scene?.key ?? '',
      parsedTopupAmount,
      topupMethodKey,
    ],
    queryFn: () =>
      quoteAdtyTopup(
        parsedTopupAmount,
        topupMethod?.id ?? '',
        scene?.key ?? 'wallet_topup',
        topupMethod?.channel_id,
        'team_topup',
        props.team.team_id
      ),
    enabled: validTopupAmount && topupMethod !== null && topupMethod.available,
    meta: { errorToast: false },
  })

  const teamQuote = teamQuoteQuery.data?.quote
  const teamQuoteAvailable = teamQuoteQuery.data?.available ?? false
  const teamQuoteError = teamQuoteQuery.isError
    ? getServerErrorMessage(teamQuoteQuery.error, t('Failed to load data'))
    : ''

  let isTeamUsdtChannel = false
  if (teamQuote && teamQuoteAvailable) {
    isTeamUsdtChannel = teamQuote.pay_currency === 'USDT'
  } else if (topupMethod) {
    isTeamUsdtChannel =
      topupMethod.kind === 'usdt' ||
      topupMethod.id.toLowerCase().startsWith('usdt') ||
      topupMethod.currency === 'USDT'
  } else {
    isTeamUsdtChannel =
      topupMethods.length > 0 &&
      topupMethods.every((item) => item.kind === 'usdt')
  }

  const hasEstimatedTeamPay =
    validTopupAmount &&
    topupMethod !== null &&
    Boolean(teamQuote) &&
    teamQuoteAvailable &&
    !teamQuoteQuery.isError

  let teamPayAmountText = isTeamUsdtChannel ? '0.00 USDT' : formatUsd(0, locale)
  let teamPayRateHint = ''
  if (hasEstimatedTeamPay && teamQuote) {
    if (teamQuote.pay_currency === 'USDT') {
      teamPayAmountText = `${formatFixedPayAmount(teamQuote.pay_amount)} USDT`
      teamPayRateHint = t('1 USDT = 1 USD')
    } else if (teamQuote.pay_currency === 'CNY') {
      teamPayAmountText = formatUsd(
        Number(teamQuote.face_usd) > 0
          ? Number(teamQuote.face_usd)
          : parsedTopupAmount,
        locale
      )
      teamPayRateHint = ''
    } else {
      teamPayAmountText = formatPaymentAmount(
        teamQuote.pay_amount,
        teamQuote.pay_currency,
        locale
      )
    }
  }

  const submitTopup = () =>
    void props.onRun(async () => {
      if (!topupMethod) return
      const body = JSON.stringify([
        props.team.team_id,
        topupAmount.trim(),
        scene?.key,
        topupMethodKey,
      ])
      if (attempt.current.body !== body) {
        attempt.current = { body, key: createIdempotencyKey() }
      }
      const response = await api.post(
        `/api/adty/teams/${props.team.team_id}/topups`,
        {
          amount_usd: topupAmount.trim(),
          payment_scene: scene?.key,
          method: topupMethod.id,
          channel_id: topupMethod.channel_id,
          device: detectPayDevice(),
        },
        {
          headers: {
            'Idempotency-Key': attempt.current.key,
          },
        }
      )
      if (!response.data?.success) {
        throw createServerError(response.data, t('Failed to save'))
      }
      updateServerClockFromResponseHeaders(response.headers)
      const order = response.data.data as AdtyOrderExt
      if (!order?.trade_no) {
        throw new Error(t('Order number not provided'))
      }
      props.onCheckoutCreated(order)
      attempt.current = { body: '', key: '' }
      setTopupAmount('')
    })

  return (
    <>
      {topupInfo.isError ? (
        <ErrorState
          className='min-h-48'
          onRetry={() => void topupInfo.refetch()}
        />
      ) : (
        <div className='flex flex-col gap-3'>
          <div className='flex flex-col gap-1'>
            <Label htmlFor='team-topup'>{t('Team top-up')}</Label>
            <Input
              id='team-topup'
              value={topupAmount}
              inputMode='numeric'
              autoComplete='off'
              aria-invalid={Boolean(topupAmountError)}
              placeholder={t('At least ${{amount}}', {
                amount: minTeamTopup,
              })}
              onChange={(event) => setTopupAmount(event.target.value)}
            />
            {topupAmountError && (
              <p className='text-destructive text-xs' role='alert'>
                {topupAmountError}
              </p>
            )}
          </div>
          {scenes.length > 1 && (
            <div className='flex flex-col gap-1'>
              <Label htmlFor='team-payment-scene'>{t('Payment scene')}</Label>
              <NativeSelect
                id='team-payment-scene'
                value={scene?.key ?? ''}
                onChange={(event) => {
                  setSceneKey(event.target.value)
                  setTopupMethodKey(null)
                }}
              >
                {scenes.map((item) => (
                  <NativeSelectOption key={item.key} value={item.key}>
                    {t(item.name)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
          )}
          <div className='flex flex-col gap-2'>
            <Label>{t('Payment method')}</Label>
            <PaymentMethodButtons
              methods={topupMethods}
              selected={topupMethodKey}
              onSelect={setTopupMethodKey}
              disabled={props.pending}
            />
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'A team top-up does not include a payment-method gift. The order stays pending until payment completion credits the shared balance.'
            )}
          </p>
          <section
            className='bg-muted/40 flex flex-col gap-3 rounded-xl border p-4 sm:p-5'
            aria-live='polite'
          >
            <div className='flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between'>
              <div className='grid flex-1 gap-3 sm:grid-cols-2 sm:gap-6'>
                <div className='flex flex-col gap-1'>
                  <span className='text-muted-foreground text-xs font-medium'>
                    {t('Estimated Credit')}
                  </span>
                  <span
                    className={cn(
                      'text-xl font-semibold tracking-tight tabular-nums',
                      validTopupAmount
                        ? 'text-foreground'
                        : 'text-muted-foreground'
                    )}
                    data-testid='team-topup-credit'
                  >
                    {formatUsd(
                      validTopupAmount ? parsedTopupAmount : 0,
                      locale
                    )}
                  </span>
                </div>
                <div className='flex flex-col gap-1 sm:border-l sm:pl-6'>
                  <div className='flex items-center gap-2'>
                    <span className='text-muted-foreground text-xs font-medium'>
                      {t('Amount Due')}
                    </span>
                    {teamQuoteQuery.isFetching && (
                      <span className='text-muted-foreground inline-flex items-center gap-1 text-xs'>
                        <Loader2
                          className='size-3 animate-spin'
                          aria-hidden='true'
                        />
                        {t('Calculating...')}
                      </span>
                    )}
                  </div>
                  <div className='flex flex-wrap items-baseline gap-2'>
                    <span
                      className={cn(
                        'text-xl font-semibold tracking-tight tabular-nums',
                        hasEstimatedTeamPay
                          ? 'text-foreground'
                          : 'text-muted-foreground'
                      )}
                      data-testid='team-topup-pay'
                    >
                      {teamPayAmountText}
                    </span>
                    {teamPayRateHint && (
                      <span className='text-muted-foreground text-xs tabular-nums'>
                        {teamPayRateHint}
                      </span>
                    )}
                  </div>
                </div>
              </div>
              <Button
                type='button'
                variant='brand'
                className='w-full shrink-0 sm:w-auto sm:min-w-28'
                disabled={
                  props.pending ||
                  !validTopupAmount ||
                  topupMethod === null ||
                  !teamQuoteAvailable ||
                  teamQuoteQuery.isFetching ||
                  teamQuoteQuery.isError
                }
                onClick={submitTopup}
              >
                {props.pending ? t('Processing...') : t('Team top-up')}
              </Button>
            </div>
            {teamQuoteQuery.data && !teamQuoteAvailable && (
              <p className='text-destructive text-sm' role='alert'>
                {t(
                  'This method cannot take this amount. Choose another method or amount.'
                )}
              </p>
            )}
            {teamQuoteError && (
              <p className='text-destructive text-sm' role='alert'>
                {teamQuoteError}
              </p>
            )}
          </section>
        </div>
      )}
      {props.pendingOrdersError && (
        <ErrorState onRetry={() => void props.onRetryPendingOrders()} />
      )}
      {props.activePendingOrders.map((order) => {
        if (order.confirming) {
          return (
            <div
              key={order.trade_no}
              className='flex flex-wrap items-center gap-2 text-sm'
            >
              {order.trade_no} ·{' '}
              {t('Transfer detected. Waiting for confirmation.')}
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => void props.onRetryPendingOrders()}
              >
                {t('Refresh')}
              </Button>
            </div>
          )
        }
        if (!canResumeTeamOrder(order)) {
          return (
            <p key={order.trade_no} className='text-muted-foreground text-sm'>
              {order.trade_no} · {t('This order has no payment channel')}
            </p>
          )
        }
        return (
          <div
            key={order.trade_no}
            className='flex flex-wrap items-center gap-2'
          >
            <Button
              type='button'
              variant='outline'
              disabled={props.pending}
              onClick={() => props.onResumeOrder(order)}
            >
              {t('Continue payment')} · {order.trade_no}
            </Button>
            <Button
              type='button'
              variant='ghost'
              size='sm'
              disabled={props.pending}
              onClick={() => props.onCancelOrder(order.trade_no)}
            >
              {t('Cancel')}
            </Button>
          </div>
        )
      })}
    </>
  )
}
