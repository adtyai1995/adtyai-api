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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { setAuthQueryData, useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd, formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'
import {
  availableUsdtNetworks,
  isValidUsdtAddress,
  uploadReferralAsset,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'
import { useAuthStore } from '@/stores/auth-store'

import {
  useWithdrawalDraft,
  useWithdrawalIntent,
} from '../shared/use-withdrawal-intent'
import { WithdrawalRecovery } from '../shared/withdrawal-recovery'
import type { SiteCommission } from './site-commission-panel'
import {
  cancelSiteInviteWithdrawal,
  createSiteInviteWithdrawal,
  fetchSiteInviteWithdrawQuote,
  freeCommissionAmountUnits,
  frozenPendingCommissionAmountUnits,
  loadSiteInviteWithdrawals,
  loadSiteInviteWithdrawRules,
  SITE_INVITE_METHODS,
  siteInviteAmountError,
  siteInviteMethodLabel,
  type SiteInviteMethod,
  type SiteInviteWithdrawQuote,
  type SiteInviteWithdrawRules,
} from './site-invite-withdraw-api'
import { SiteInviteWithdrawHistory } from './site-invite-withdraw-history'

/** Site-customer commission withdrawals, including historical commissions. */
export function SiteInviteWithdrawPanel(props: {
  rows: SiteCommission[]
  netWithdrawableBySite?: Record<string, string>
  pendingNegativeBySite?: Record<string, string>
  onChanged: () => void
  legacyMode?: boolean
}) {
  const { t } = useTranslation()
  const legacyMode = props.legacyMode === true
  const sites = [...new Set(props.rows.map((row) => row.site_id ?? 0))]
  const [selected, setSelected] = useState(sites[0])
  const current = sites.includes(selected) ? selected : sites[0]
  const currentKey = String(current ?? 0)
  return (
    <>
      {legacyMode && sites.some((id) => id > 0) && (
        <NativeSelect
          aria-label={t('Site')}
          value={current}
          onChange={(e) => setSelected(Number(e.target.value))}
        >
          {sites.map((id) => (
            <NativeSelectOption key={id} value={id}>
              {t('Site')} #{id}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      )}
      <SiteWithdrawForm
        key={current}
        siteId={current ?? 0}
        rows={props.rows.filter((row) => (row.site_id ?? 0) === current)}
        netWithdrawableUsd={props.netWithdrawableBySite?.[currentKey]}
        pendingNegativeUsd={props.pendingNegativeBySite?.[currentKey]}
        legacyMode={legacyMode}
        onChanged={props.onChanged}
      />
    </>
  )
}

function SiteWithdrawForm(props: {
  siteId: number
  rows: SiteCommission[]
  netWithdrawableUsd?: string
  pendingNegativeUsd?: string
  legacyMode: boolean
  onChanged: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const rules = useAuthQuery({
    queryKey: ['adty-site-invite-withdraw-rules', props.siteId],
    enabled: props.rows.length > 0,
    queryFn: () => loadSiteInviteWithdrawRules(props.siteId),
  })
  const history = useAuthQuery({
    queryKey: [
      'adty-site-invite-withdrawals',
      props.legacyMode ? props.siteId : 0,
    ],
    queryFn: loadSiteInviteWithdrawals,
  })
  const [selectedMethod, setMethod] = useState<SiteInviteMethod>('balance')
  const allowBalance = useAuthStore(
    (state) => !state.auth.user?.is_team_employee
  )
  const [amount, setAmount] = useState('')
  const [network, setNetwork] = useState<UsdtNetwork | ''>('')
  const [address, setAddress] = useState('')
  const [payee, setPayee] = useState('')
  const [alipayAccount, setAlipayAccount] = useState('')
  const [qrUrl, setQrUrl] = useState('')
  const [offer, setOffer] = useState<{
    quote: SiteInviteWithdrawQuote
    draft: () => boolean
    changed: boolean
  } | null>(null)
  const qrFileRef = useRef<HTMLInputElement | null>(null)
  const intent = useWithdrawalIntent(
    '/api/adty/site-commissions/withdrawals',
    props.siteId
  )
  const safeQrUrl = toSafeAssetOrHttpUrl(qrUrl)

  const visibleMethods = useMemo<SiteInviteMethod[]>(
    () =>
      SITE_INVITE_METHODS.filter((item) =>
        item === 'balance'
          ? allowBalance
          : rules.data?.methods?.includes(item) === true
      ),
    [rules.data?.methods, allowBalance]
  )
  const method = visibleMethods.includes(selectedMethod)
    ? selectedMethod
    : (visibleMethods[0] ?? 'usdt')
  const enabledNetworks = useMemo(
    () => availableUsdtNetworks(rules.data?.usdt_networks),
    [rules.data?.usdt_networks]
  )

  useEffect(() => {
    if (enabledNetworks.length === 1) {
      if (network !== enabledNetworks[0]) {
        setAddress('')
        setNetwork(enabledNetworks[0])
      }
    } else if (network !== '' && !enabledNetworks.includes(network)) {
      setNetwork('')
      setAddress('')
    }
  }, [enabledNetworks, network])

  const nowSeconds = Math.floor(Date.now() / 1000)
  const serverNetMicros =
    props.netWithdrawableUsd !== undefined
      ? parseUsdUnits(props.netWithdrawableUsd, { overflow: 'truncate' })
      : null
  const pendingNegativeMicros =
    props.pendingNegativeUsd !== undefined
      ? (parseUsdUnits(props.pendingNegativeUsd, { overflow: 'ceil' }) ?? 0n)
      : 0n
  const rowSumMicros = props.rows.reduce(
    (sum, row) => sum + freeCommissionAmountUnits(row, nowSeconds),
    0n
  )
  const frozenPendingMicros = props.rows.reduce(
    (sum, row) => sum + frozenPendingCommissionAmountUnits(row, nowSeconds),
    0n
  )
  const frozenPending = Number(formatUsdUnits(frozenPendingMicros))
  let availableMicros = rowSumMicros
  if (serverNetMicros !== null) {
    availableMicros = serverNetMicros > 0n ? serverNetMicros : 0n
  }
  const available = Number(formatUsdUnits(availableMicros))
  const amountMicros = parseUsdUnits(amount)
  const rawMinUsd = rules.data?.min_usd?.trim() ?? ''
  const minimumMicros =
    rawMinUsd === ''
      ? 0n
      : (parseUsdUnits(rawMinUsd, { overflow: 'ceil' }) ?? 0n)
  const isCny = method === 'alipay'
  const usdtEnabled = visibleMethods.includes('usdt')
  const alipayEnabled = visibleMethods.includes('alipay')
  const cashReady = usdtEnabled || alipayEnabled

  const fee = rules.data?.usdt_network_fees?.[network] ?? '0'
  const draft = useWithdrawalDraft([
    props.siteId,
    method,
    amount,
    network,
    address,
    payee,
    alipayAccount,
    safeQrUrl,
    fee,
    visibleMethods.includes(method),
    enabledNetworks.includes(network as UsdtNetwork),
    rules.data?.min_usd,
    rules.data?.cny_rate,
  ])
  const confirmation = offer?.draft === draft ? offer.quote : null
  const netUnits = (amountMicros ?? 0n) - (parseUsdUnits(fee) ?? 0n)
  const usdtPayoutUnits = netUnits > 0n ? ((netUnits + 50n) / 100n) * 100n : 0n
  const rulesSummary = useMemo(() => {
    if (!cashReady) return ''
    const parts: string[] = []
    if (rules.data?.min_usd) {
      parts.push(t('Minimum {{min}} USD', { min: rules.data.min_usd }))
    }
    if (alipayEnabled && rules.data?.cny_rate) {
      parts.push(t('CNY rate {{rate}}', { rate: rules.data.cny_rate }))
    }
    return parts.join(' · ')
  }, [cashReady, alipayEnabled, rules.data?.min_usd, rules.data?.cny_rate, t])

  const validateAmount = (): string => {
    if (amount.trim() === '') return ''
    const error = siteInviteAmountError(
      t,
      amountMicros,
      method,
      availableMicros
    )
    if (error || amountMicros === null) return error
    if (method !== 'balance' && amountMicros < minimumMicros) {
      return t('The minimum withdrawal is ${{amount}}', {
        amount: rules.data?.min_usd,
      })
    }
    if (method === 'usdt' && network && usdtPayoutUnits <= 0n) {
      return t('The payout amount is too small')
    }
    return ''
  }
  const validateDestination = (): string => {
    if (amount.trim() === '') return ''
    if (!visibleMethods.includes(method)) {
      return t('This withdrawal method is not available yet')
    }
    if (method === 'usdt') {
      if (network === '' || !enabledNetworks.includes(network)) {
        return t('Choose a network')
      }
      if (!isValidUsdtAddress(network, address)) {
        return t('The address does not match the {{network}} network', {
          network: usdtNetworkLabel(network),
        })
      }
    }
    if (isCny && (payee.trim() === '' || alipayAccount.trim() === '')) {
      return t('Enter the payee real name and Alipay account')
    }
    return ''
  }
  const amountError = validateAmount()
  const error = amountError || validateDestination()

  const refresh = () => {
    props.onChanged()
    void client.invalidateQueries({
      queryKey: ['adty-site-invite-withdrawals'],
    })
  }
  const reset = () => {
    setAmount('')
    setAddress('')
    setPayee('')
    setAlipayAccount('')
    setQrUrl('')
    if (qrFileRef.current) qrFileRef.current.value = ''
    setNetwork(enabledNetworks.length === 1 ? enabledNetworks[0] : '')
    setOffer(null)
  }

  function showQuote(
    quote: SiteInviteWithdrawQuote,
    submitted: () => boolean,
    changed: boolean
  ) {
    if (quote.quote_id) {
      setOffer({ quote, draft: submitted, changed })
      return
    }
    setOffer(null)
    const chain = quote.network
    if (chain) {
      setAuthQueryData<SiteInviteWithdrawRules>(
        client,
        ['adty-site-invite-withdraw-rules', props.siteId],
        (current) =>
          current && {
            ...current,
            usdt_network_fees: {
              ...current.usdt_network_fees,
              [chain]: quote.fee_usd,
            },
          }
      )
    }
    void rules.refetch()
    toast.info(t('The payout amount is too small'))
  }

  const submit = useMutation({
    mutationFn: async ({
      confirmedQuote,
      draft: submitted,
    }: {
      confirmedQuote: SiteInviteWithdrawQuote | null
      draft: () => boolean
    }) => {
      if (!submitted()) return null
      let accountNo = ''
      if (method === 'usdt') {
        accountNo = address.trim()
      } else if (isCny) {
        accountNo = alipayAccount.trim()
      }
      const body = {
        siteId: props.siteId,
        amount: amount.trim(),
        method,
        network: method === 'usdt' ? network : '',
        accountNo,
        accountName: isCny ? payee.trim() : '',
        qrUrl: isCny && safeQrUrl ? safeQrUrl : '',
        expectedQuoteId: confirmedQuote?.quote_id ?? '',
      }
      const key = await intent.prepare({
        amount: body.amount,
        method,
        quote: body.expectedQuoteId,
      })
      if (!key) return { kind: 'recovered' as const }
      if (!submitted()) return null
      const result = await createSiteInviteWithdrawal({
        ...body,
        idempotencyKey: key,
      })
      if (result.kind === 'ok') {
        intent.accept(key)
      } else if (result.kind === 'quote_changed') {
        intent.clear(key)
      }
      return result
    },
    onSuccess: (result, { draft: submitted }) => {
      if (!result) return
      if (!submitted()) {
        if (result.kind !== 'quote_changed') refresh()
        return
      }
      if (result.kind === 'quote_changed') {
        showQuote(result.quote, submitted, true)
        return
      }
      if (result.kind === 'recovered') {
        reset()
        refresh()
        return
      }
      toast.success(
        method === 'balance'
          ? t('Transferred to your balance')
          : t('Withdrawal submitted')
      )
      reset()
      refresh()
    },
    onError: (err, { confirmedQuote, draft: submitted }) => {
      if (confirmedQuote && submitted()) {
        setOffer(null)
        void rules.refetch()
      }
      handleServerError(err)
    },
  })

  const upload = useMutation({
    mutationFn: (file: File) => uploadReferralAsset(file),
    onSuccess: (url) => {
      const safe = toSafeAssetOrHttpUrl(url)
      if (!safe) {
        toast.error(t('Invalid payment QR code URL'))
        return
      }
      setQrUrl(safe)
    },
    onError: (err) => handleServerError(err),
  })

  const cancel = useMutation({
    mutationFn: cancelSiteInviteWithdrawal,
    onSettled: refresh,
    onError: (err) => handleServerError(err),
  })

  const quote = useMutation({
    mutationFn: async (submitted: () => boolean) => {
      if (intent.saved && (await intent.check())) return null
      if (!submitted()) return null
      return fetchSiteInviteWithdrawQuote(
        props.siteId,
        amount.trim(),
        method,
        network
      )
    },
    onSuccess: (value, submitted) => {
      if (!submitted()) return
      if (!value) {
        reset()
        refresh()
        return
      }
      showQuote(value, submitted, false)
    },
    onError: (err) => handleServerError(err),
  })

  const confirmationTitle =
    method === 'usdt'
      ? t('Confirm the USDT withdrawal')
      : t('Invite commission withdrawal')

  const onSubmit = () => {
    if (error || amount.trim() === '') return
    if (method !== 'balance') {
      quote.mutate(draft)
      return
    }
    submit.mutate({ confirmedQuote: null, draft })
  }

  return (
    <div
      className='flex flex-col gap-4'
      aria-label={t('Invite commission withdrawal')}
    >
      <div className='flex flex-col gap-1'>
        <h3 className='text-sm font-medium'>
          {t('Invite commission withdrawal')}
        </h3>
        <p className='text-muted-foreground text-sm'>
          {t(
            'The site owner reviews and pays cash withdrawals while the site is active. After it closes, the main site’s referral finance team takes over.'
          )}
        </p>
        {allowBalance && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'Transferring to your balance credits your account immediately. Cash withdrawals are completed after review and payout.'
            )}
          </p>
        )}
        <p className='text-sm tabular-nums'>
          {t('Withdrawable: {{amount}}', {
            amount: formatUsd(available, locale, 8),
          })}
        </p>
        {frozenPendingMicros > 0n && (
          <p className='text-muted-foreground text-xs tabular-nums'>
            {t('Pending release: {{amount}}', {
              amount: formatUsd(frozenPending, locale, 8),
            })}
          </p>
        )}
        {pendingNegativeMicros > 0n && (
          <p className='text-muted-foreground text-xs tabular-nums'>
            {t('Pending negative offset: {{amount}} USD', {
              amount: formatUsdUnits(pendingNegativeMicros),
            })}
          </p>
        )}
      </div>
      {rules.isError && <ErrorState onRetry={() => void rules.refetch()} />}
      {rules.data && !cashReady && (
        <p className='text-muted-foreground text-sm'>
          {allowBalance
            ? t(
                'Cash withdrawals are not enabled yet. You can still transfer to your account balance.'
              )
            : t('This withdrawal method is not available yet')}
        </p>
      )}
      {cashReady && rulesSummary && (
        <p className='text-muted-foreground text-sm tabular-nums'>
          {rulesSummary}
        </p>
      )}
      <WithdrawalRecovery
        intent={intent}
        busy={submit.isPending}
        onReset={reset}
        onRecovered={refresh}
      />
      {props.rows.length > 0 &&
        visibleMethods.length > 0 &&
        !intent.saved?.accepted && (
          <form
            className='flex flex-col gap-4'
            onSubmit={(event) => {
              event.preventDefault()
              onSubmit()
            }}
          >
            <fieldset
              disabled={quote.isPending || submit.isPending}
              className='flex flex-col gap-4'
            >
              <fieldset className='flex flex-col gap-2'>
                <legend className='text-sm font-medium'>
                  {t('Withdraw to')}
                </legend>
                <div className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
                  {visibleMethods.map((item) => (
                    <Button
                      key={item}
                      type='button'
                      variant='outline'
                      aria-pressed={method === item}
                      className={
                        method === item
                          ? 'border-foreground bg-foreground/5'
                          : ''
                      }
                      onClick={() => setMethod(item)}
                    >
                      {t(siteInviteMethodLabel(item))}
                    </Button>
                  ))}
                </div>
              </fieldset>
              <div className='flex flex-col gap-2'>
                <Label htmlFor='site-invite-withdraw-amount'>
                  {t('Amount USD')}
                </Label>
                <Input
                  id='site-invite-withdraw-amount'
                  value={amount}
                  inputMode='decimal'
                  autoComplete='off'
                  aria-invalid={!!amountError}
                  aria-describedby={
                    amountError
                      ? 'site-invite-withdraw-amount-error'
                      : undefined
                  }
                  onChange={(event) => setAmount(event.target.value)}
                />
                <FieldError id='site-invite-withdraw-amount-error'>
                  {amountError}
                </FieldError>
                {method === 'balance' && (
                  <p className='text-muted-foreground text-sm'>
                    {t('Credited to your balance right away, no fee.')}
                  </p>
                )}
              </div>
              {method === 'usdt' && usdtEnabled && (
                <>
                  <div className='flex flex-col gap-2'>
                    <Label htmlFor='site-invite-withdraw-network'>
                      {t('Network')}
                    </Label>
                    <NativeSelect
                      id='site-invite-withdraw-network'
                      value={network}
                      onChange={(event) => {
                        setNetwork(event.target.value as UsdtNetwork | '')
                        setAddress('')
                      }}
                    >
                      {enabledNetworks.length > 1 && (
                        <NativeSelectOption value=''>
                          {t('Choose a network')}
                        </NativeSelectOption>
                      )}
                      {enabledNetworks.map((item) => (
                        <NativeSelectOption key={item} value={item}>
                          {usdtNetworkLabel(item)}
                        </NativeSelectOption>
                      ))}
                    </NativeSelect>
                    {network && (
                      <p className='text-muted-foreground text-sm'>
                        {t('{{network}} withdrawal fee: {{fee}} USDT', {
                          network: usdtNetworkLabel(network),
                          fee,
                        })}
                        {amountMicros !== null && !amountError && (
                          <>
                            {' '}
                            · {t('Payout amount')}{' '}
                            {formatUsdUnits(usdtPayoutUnits)} USDT
                          </>
                        )}
                      </p>
                    )}
                  </div>
                  <div className='flex flex-col gap-2'>
                    <Label htmlFor='site-invite-withdraw-address'>
                      {t('USDT address')}
                    </Label>
                    <Input
                      id='site-invite-withdraw-address'
                      value={address}
                      autoComplete='off'
                      disabled={network === ''}
                      onChange={(event) => setAddress(event.target.value)}
                    />
                  </div>
                </>
              )}
              {isCny && alipayEnabled && (
                <>
                  <div className='flex flex-col gap-2'>
                    <Label htmlFor='site-invite-withdraw-payee'>
                      {t('Payee real name')}
                    </Label>
                    <Input
                      id='site-invite-withdraw-payee'
                      maxLength={64}
                      value={payee}
                      autoComplete='name'
                      onChange={(event) => setPayee(event.target.value)}
                    />
                  </div>
                  <div className='flex flex-col gap-2'>
                    <Label htmlFor='site-invite-withdraw-alipay-account'>
                      {t('Alipay account')}
                    </Label>
                    <Input
                      id='site-invite-withdraw-alipay-account'
                      maxLength={128}
                      value={alipayAccount}
                      autoComplete='off'
                      placeholder={t('Phone number or email')}
                      onChange={(event) => setAlipayAccount(event.target.value)}
                    />
                  </div>
                  <div className='flex flex-col gap-2'>
                    <Label htmlFor='site-invite-withdraw-qr'>
                      {t('Payment QR code (optional)')}
                    </Label>
                    <Input
                      ref={qrFileRef}
                      id='site-invite-withdraw-qr'
                      type='file'
                      accept='image/png,image/jpeg,image/webp'
                      onChange={(event) => {
                        const file = event.target.files?.[0]
                        if (file) upload.mutate(file)
                      }}
                    />
                    {safeQrUrl && (
                      <div className='flex items-start gap-2 pt-1'>
                        <img
                          src={safeQrUrl}
                          alt={t('Payment QR code')}
                          className='h-36 w-36 rounded-lg border object-contain'
                        />
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          onClick={() => {
                            setQrUrl('')
                            if (qrFileRef.current) qrFileRef.current.value = ''
                          }}
                        >
                          <X className='size-3.5' aria-hidden='true' />
                          {t('Remove')}
                        </Button>
                      </div>
                    )}
                  </div>
                </>
              )}
              {!amountError && error !== '' && (
                <p className='text-destructive text-sm' role='alert'>
                  {error}
                </p>
              )}
              <div>
                <Button
                  type='submit'
                  variant='outline'
                  disabled={
                    amount.trim() === '' ||
                    error !== '' ||
                    quote.isPending ||
                    submit.isPending ||
                    upload.isPending
                  }
                >
                  {t('Submit withdrawal')}
                </Button>
              </div>
            </fieldset>
          </form>
        )}
      {history.isError && <ErrorState onRetry={() => void history.refetch()} />}
      <SiteInviteWithdrawHistory
        rows={history.data ?? []}
        siteId={props.siteId}
        legacyMode={props.legacyMode}
        cancelPending={cancel.isPending}
        onCancel={(id) => cancel.mutate(id)}
      />
      <ConfirmDialog
        open={confirmation !== null && !error}
        onOpenChange={(open) => {
          if (!open) setOffer(null)
        }}
        title={
          offer?.changed
            ? t('Withdrawal quote changed. Confirm the updated amount.')
            : confirmationTitle
        }
        desc={
          <div className='flex flex-col gap-2 text-sm'>
            {method === 'usdt' ? (
              <>
                <p>
                  {usdtNetworkLabel(network)} ·{' '}
                  <span className='font-mono break-all'>{address}</span>
                </p>
                <p>
                  {t('USDT withdrawal fee (USDT)')} {confirmation?.fee_usd}
                </p>
                <p className='text-destructive'>
                  {t('A wrong network or address cannot be recovered.')}
                </p>
              </>
            ) : (
              <p>
                {[payee.trim(), alipayAccount.trim()]
                  .filter(Boolean)
                  .join(' · ')}{' '}
                ·{' '}
                {t('1 USD = {{rate}} CNY. You receive ¥{{cny}}.', {
                  rate: confirmation?.rate,
                  cny: confirmation?.payout_amount,
                })}
              </p>
            )}
            <p>
              {t('Payout amount')} {confirmation?.payout_amount}{' '}
              {confirmation?.payout_currency}
            </p>
          </div>
        }
        confirmText={t('Confirm')}
        isLoading={submit.isPending}
        handleConfirm={() => {
          if (confirmation && !error) {
            submit.mutate({ confirmedQuote: confirmation, draft })
          }
        }}
      />
    </div>
  )
}
