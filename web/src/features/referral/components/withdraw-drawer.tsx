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
import { isAxiosError } from 'axios'
import { X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import {
  formatUsd,
  formatUsdUnits,
  maxBigInt,
  parseUsdUnits,
  USD_SCALE_FACTOR,
} from '@/lib/money-bigint'
import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'
import {
  ADDRESS_HINTS,
  isValidUsdtAddress,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'
import { useAuthStore } from '@/stores/auth-store'

import {
  createReferralWithdrawal,
  uploadReferralAsset,
  type RateChange,
} from '../api'
import {
  availableUsdtNetworks,
  availableWithdrawalTargets,
  WITHDRAWAL_TARGET_LABELS,
} from '../lib/labels'
import {
  useWithdrawalDraft,
  useWithdrawalIntent,
} from '../shared/use-withdrawal-intent'
import { WithdrawalRecovery } from '../shared/withdrawal-recovery'
import type { ActiveWithdrawalAccountType, ReferralProfile } from '../types'

type WithdrawDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  profile: ReferralProfile
  onRefreshProfile: () => void
  onDone: () => void
}

function hasAtMostDecimalPlaces(raw: string, maxDecimals: number): boolean {
  return (
    parseUsdUnits(raw, {
      allowNegative: false,
      maxDecimals,
      overflow: 'reject',
    }) !== null
  )
}

function formatFixedTwoDecimals(raw: string): string {
  const units = parseUsdUnits(raw, {
    allowNegative: false,
    overflow: 'truncate',
  })
  if (units === null) return ''
  return formatUsdUnits(units, { minFractionDigits: 2 })
}

/** Exact fixed-point CNY calculation (half-up to 2 decimals) via shared 1e8 units. */
function computeCnyPreview(usdRaw: string, rateRaw: string): string {
  const usdUnits = parseUsdUnits(usdRaw, {
    allowNegative: false,
    overflow: 'reject',
  })
  const rateUnits = parseUsdUnits(rateRaw, {
    allowNegative: false,
    overflow: 'reject',
  })
  if (
    usdUnits === null ||
    rateUnits === null ||
    usdUnits <= 0n ||
    rateUnits <= 0n
  ) {
    return ''
  }
  const divisor = USD_SCALE_FACTOR * 1_000_000n
  const cents = (usdUnits * rateUnits + divisor / 2n) / divisor
  const whole = cents / 100n
  const frac = (cents % 100n).toString().padStart(2, '0')
  return `${whole.toString()}.${frac}`
}

export function WithdrawDrawer(props: WithdrawDrawerProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const profile = props.profile
  const allowBalance = useAuthStore(
    (state) => !state.auth.user?.is_team_employee
  )
  const targets = useMemo(
    () => availableWithdrawalTargets(profile, allowBalance),
    [profile, allowBalance]
  )
  const enabledNetworks = useMemo(
    () => availableUsdtNetworks(profile.withdraw_usdt_networks),
    [profile.withdraw_usdt_networks]
  )
  const [selectedTarget, setTarget] =
    useState<ActiveWithdrawalAccountType>('balance')
  const target = targets.includes(selectedTarget)
    ? selectedTarget
    : (targets[0] ?? 'usdt')
  const [amount, setAmount] = useState('')
  const [network, setNetwork] = useState<UsdtNetwork | ''>(() =>
    enabledNetworks.length === 1 ? enabledNetworks[0] : ''
  )
  const [address, setAddress] = useState('')
  const [payee, setPayee] = useState('')
  const [alipayAccount, setAlipayAccount] = useState('')
  const [qrUrl, setQrUrl] = useState('')
  const [cnyRate, setCnyRate] = useState(profile.cny_rate)
  const [confirmation, setConfirmation] = useState<{
    draft: () => boolean
  } | null>(null)
  const [changedFees, setChangedFees] = useState<{
    profile: ReferralProfile
    fees: Record<string, string>
  } | null>(null)
  useEffect(() => {
    if (!props.open) setChangedFees(null)
  }, [props.open])
  const [rateChange, setRateChange] = useState<
    (RateChange & { draft: () => boolean }) | null
  >(null)
  const localIntent = useRef<{ signature: string; key: string } | null>(null)
  const intent = useWithdrawalIntent('/api/user/referral/withdrawals', 0)
  const qrFileRef = useRef<HTMLInputElement | null>(null)
  const safeQrUrl = toSafeAssetOrHttpUrl(qrUrl)
  const draft = useWithdrawalDraft([
    props.open,
    profile.affiliate?.user_id,
    target,
    amount,
    network,
    address,
    payee,
    alipayAccount,
    safeQrUrl,
    targets.includes(target),
    enabledNetworks.includes(network as UsdtNetwork),
    profile.usdt_network_fees?.[network],
    profile.min_withdraw_usd,
    profile.cny_rate,
  ])

  useEffect(() => {
    if (rateChange?.draft !== draft) {
      setCnyRate(profile.cny_rate)
    }
  }, [profile.cny_rate, rateChange, draft])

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

  const parsedWithdrawableUnits =
    profile.withdrawable_amount !== undefined
      ? parseUsdUnits(profile.withdrawable_amount, { overflow: 'truncate' })
      : null
  const fallbackAvailableUnits =
    parseUsdUnits(String(profile.account.available_amount ?? 0), {
      overflow: 'truncate',
    }) ?? 0n
  const availableUnits = maxBigInt(
    0n,
    parsedWithdrawableUnits ?? fallbackAvailableUnits
  )
  const parsedPendingNegativeUnits = parseUsdUnits(
    profile.pending_negative_usd ?? '0',
    { overflow: 'truncate' }
  )
  const pendingNegativeUnits =
    parsedPendingNegativeUnits !== null && parsedPendingNegativeUnits > 0n
      ? parsedPendingNegativeUnits
      : 0n
  const trimmedAmount = amount.trim()
  const amountUnits = parseUsdUnits(trimmedAmount, {
    allowNegative: false,
    overflow: 'truncate',
  })
  const profileFee = profile.usdt_network_fees?.[network] ?? '0'
  const correction =
    changedFees?.profile === profile ? changedFees.fees[network] : undefined
  const feeUnits =
    parseUsdUnits(correction ?? profileFee, {
      allowNegative: false,
      overflow: 'truncate',
    }) ?? 0n
  const minimumUnits =
    parseUsdUnits(String(profile.min_withdraw_usd ?? 0), {
      allowNegative: false,
      overflow: 'truncate',
    }) ?? 0n
  const isAlipay = target === 'alipay'
  const cnyAmount =
    isAlipay &&
    amountUnits !== null &&
    amountUnits > 0n &&
    hasAtMostDecimalPlaces(trimmedAmount, 2)
      ? computeCnyPreview(trimmedAmount, cnyRate)
      : ''
  const netUnits =
    amountUnits !== null
      ? ((maxBigInt(0n, amountUnits - feeUnits) + 50n) / 100n) * 100n
      : 0n
  const feeDisplay = formatUsdUnits(feeUnits, { minFractionDigits: 2 })
  const netDisplay = formatUsdUnits(netUnits, { minFractionDigits: 2 })

  const validate = (): string => {
    if (amountUnits === null || amountUnits <= 0n) {
      return t('Enter a withdrawal amount')
    }
    if (target === 'usdt') {
      if (!hasAtMostDecimalPlaces(trimmedAmount, 6)) {
        return t('Amount can have at most 6 decimal places')
      }
    } else if (!hasAtMostDecimalPlaces(trimmedAmount, 2)) {
      return t('Amount can have at most 2 decimal places')
    }
    if (amountUnits > availableUnits) {
      return t('Not enough withdrawable commission')
    }
    if (target !== 'balance' && amountUnits < minimumUnits) {
      return t('The minimum withdrawal is ${{amount}}', {
        amount: formatUsdUnits(minimumUnits),
      })
    }
    if (target === 'usdt') {
      if (network === '' || !enabledNetworks.includes(network)) {
        return t('Choose a network')
      }
      if (!isValidUsdtAddress(network, address)) {
        return t('The address does not match the {{network}} network', {
          network: usdtNetworkLabel(network),
        })
      }
      if (netUnits <= 0n) {
        return t('The amount must be larger than the network fee')
      }
    }
    if (isAlipay && (payee.trim() === '' || alipayAccount.trim() === '')) {
      return t('Enter the payee real name and Alipay account')
    }
    return ''
  }
  const error = validate()

  const reset = () => {
    localIntent.current = null
    setConfirmation(null)
    setRateChange(null)
    setChangedFees(null)
    setAmount('')
    setAddress('')
    setPayee('')
    setAlipayAccount('')
    setQrUrl('')
    if (qrFileRef.current) qrFileRef.current.value = ''
    setNetwork(enabledNetworks.length === 1 ? enabledNetworks[0] : '')
  }

  const submit = useMutation({
    mutationFn: async ({
      expectedRate,
      draft: submitted,
    }: {
      expectedRate: string
      draft: () => boolean
    }) => {
      if (!submitted()) return null
      let accountNo: string | undefined
      if (target === 'usdt') {
        accountNo = address.trim()
      } else if (isAlipay) {
        accountNo = alipayAccount.trim()
      }
      const normalizedAmount =
        target === 'usdt'
          ? formatUsdUnits(amountUnits ?? 0n, { minFractionDigits: 2 })
          : formatFixedTwoDecimals(trimmedAmount)
      const normalizedQr = isAlipay && safeQrUrl ? safeQrUrl : undefined
      const normalizedAccountName = isAlipay ? payee.trim() : undefined
      const normalizedNetwork = target === 'usdt' ? network : undefined
      const normalizedExpectedRate = isAlipay ? expectedRate : undefined
      const request = {
        amount: normalizedAmount,
        account_type: target,
        account_network: normalizedNetwork,
        account_no: accountNo,
        account_name: normalizedAccountName,
        qr_image_url: normalizedQr,
        expected_usdt_fee: target === 'usdt' ? feeDisplay : undefined,
        expected_usdt_net: target === 'usdt' ? netDisplay : undefined,
        expected_cny_rate: normalizedExpectedRate,
      }
      if (target === 'usdt' || intent.saved) {
        const key = await intent.prepare({
          amount: normalizedAmount,
          method: target,
        })
        if (!key) return { kind: 'recovered' as const }
        if (!submitted()) return null
        const result = await createReferralWithdrawal({
          ...request,
          idempotency_key: key,
        })
        if (result.kind === 'ok') intent.accept(key, result.withdrawal.id)
        return result
      }
      const signature = JSON.stringify(request)
      if (localIntent.current?.signature !== signature) {
        localIntent.current = { signature, key: createIdempotencyKey() }
      }
      return createReferralWithdrawal({
        ...request,
        idempotency_key: localIntent.current.key,
      })
    },
    onSuccess: (result, { draft: submitted }) => {
      if (!result) return
      if (!submitted()) {
        if (result.kind === 'ok' || result.kind === 'recovered') props.onDone()
        return
      }
      if (result.kind === 'fee_changed') {
        setChangedFees((prev) => ({
          profile,
          fees: {
            ...(prev?.profile === profile ? prev.fees : {}),
            [result.network]: result.fee,
          },
        }))
        props.onRefreshProfile()
        const payable = (parseUsdUnits(result.net) ?? 0n) > 0n
        toast.info(
          payable
            ? t('The network fee has changed. Confirm the new amount')
            : t('The amount must be larger than the network fee')
        )
        setConfirmation(payable ? { draft: submitted } : null)
        return
      }
      if (result.kind === 'rate_changed') {
        localIntent.current = null
        setRateChange({ ...result, draft: submitted })
        return
      }
      if (result.kind === 'recovered') {
        reset()
        props.onDone()
        return
      }
      toast.success(
        target === 'balance'
          ? t('Transferred to your balance')
          : t('Withdrawal submitted')
      )
      reset()
      props.onDone()
      props.onOpenChange(false)
    },
    onError: (err) => {
      if (isAxiosError(err) && err.response?.status === 409) {
        localIntent.current = null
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

  const onSubmit = () => {
    if (error) return
    if (target === 'usdt' || isAlipay) {
      setConfirmation({ draft })
      return
    }
    submit.mutate({ expectedRate: cnyRate, draft })
  }

  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent className={sideDrawerContentClassName('sm:max-w-lg')}>
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>{t('Withdraw commission')}</SheetTitle>
          <SheetDescription>
            {t('Withdrawable: {{amount}}', {
              amount: formatUsd(
                Number(formatUsdUnits(availableUnits)),
                locale,
                6
              ),
            })}
            {pendingNegativeUnits > 0n
              ? ` · ${t('Pending negative offset: {{amount}} USD', {
                  amount:
                    profile.pending_negative_usd ??
                    formatUsdUnits(pendingNegativeUnits),
                })}`
              : ''}
          </SheetDescription>
        </SheetHeader>
        <WithdrawalRecovery
          intent={intent}
          busy={submit.isPending}
          onReset={reset}
          onRecovered={props.onDone}
        />
        {targets.length > 0 && !intent.saved?.accepted && (
          <form
            noValidate
            className={sideDrawerFormClassName()}
            onSubmit={(event) => {
              event.preventDefault()
              onSubmit()
            }}
          >
            <fieldset className='space-y-2'>
              <legend className='text-sm font-medium'>
                {t('Withdraw to')}
              </legend>
              <div className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
                {targets.map((item) => (
                  <Button
                    key={item}
                    type='button'
                    variant='outline'
                    aria-pressed={target === item}
                    className={
                      target === item ? 'border-foreground bg-foreground/5' : ''
                    }
                    onClick={() => setTarget(item)}
                  >
                    {t(WITHDRAWAL_TARGET_LABELS[item])}
                  </Button>
                ))}
              </div>
            </fieldset>

            <div className='space-y-2'>
              <Label htmlFor='withdraw-amount'>{t('Amount (USD)')}</Label>
              <Input
                id='withdraw-amount'
                type='number'
                min={0}
                step={target === 'usdt' ? '0.000001' : '0.01'}
                value={amount}
                onChange={(event) => setAmount(event.target.value)}
              />
              {target === 'balance' && (
                <p className='text-muted-foreground text-xs'>
                  {t('Credited to your balance right away, no fee.')}
                </p>
              )}
            </div>

            {target === 'usdt' && (
              <>
                <div className='space-y-2'>
                  <Label htmlFor='withdraw-network'>{t('Network')}</Label>
                  <NativeSelect
                    id='withdraw-network'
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
                </div>
                <div className='space-y-2'>
                  <Label htmlFor='withdraw-address'>{t('USDT address')}</Label>
                  <Input
                    id='withdraw-address'
                    value={address}
                    disabled={network === ''}
                    placeholder={network ? t(ADDRESS_HINTS[network]) : ''}
                    aria-invalid={
                      address !== '' &&
                      network !== '' &&
                      !isValidUsdtAddress(network, address)
                    }
                    onChange={(event) => setAddress(event.target.value)}
                  />
                </div>
                {network && (
                  <p className='text-muted-foreground text-sm'>
                    {t('Network fee {{fee}} USDT, you receive {{net}} USDT', {
                      fee: feeDisplay,
                      net: netDisplay,
                    })}
                  </p>
                )}
              </>
            )}

            {isAlipay && (
              <>
                <Alert>
                  <AlertDescription>
                    {t(
                      'Current rate 1 USD = {{rate}} CNY, updated {{time}}. You receive ¥{{cny}}.',
                      {
                        rate: cnyRate,
                        time: formatTimestamp(profile.cny_rate_updated_at),
                        cny: cnyAmount || '0.00',
                      }
                    )}
                  </AlertDescription>
                </Alert>
                <div className='space-y-2'>
                  <Label htmlFor='withdraw-payee'>{t('Payee real name')}</Label>
                  <Input
                    id='withdraw-payee'
                    maxLength={64}
                    value={payee}
                    onChange={(event) => setPayee(event.target.value)}
                  />
                </div>
                <div className='space-y-2'>
                  <Label htmlFor='withdraw-alipay-account'>
                    {t('Alipay account')}
                  </Label>
                  <Input
                    id='withdraw-alipay-account'
                    maxLength={128}
                    value={alipayAccount}
                    placeholder={t('Phone number or email')}
                    onChange={(event) => setAlipayAccount(event.target.value)}
                  />
                </div>
                <div className='space-y-2'>
                  <Label htmlFor='withdraw-qr'>
                    {t('Payment QR code (optional)')}
                  </Label>
                  <Input
                    ref={qrFileRef}
                    id='withdraw-qr'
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

            {error && amount !== '' && (
              <p className='text-destructive text-sm' role='alert'>
                {error}
              </p>
            )}
            <div className='flex justify-end gap-2'>
              <Button
                type='button'
                variant='outline'
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button
                variant='brand'
                type='submit'
                disabled={
                  Boolean(error) || submit.isPending || upload.isPending
                }
              >
                {t('Submit')}
              </Button>
            </div>
          </form>
        )}
      </SheetContent>

      <ConfirmDialog
        open={target === 'usdt' && confirmation?.draft === draft && !error}
        onOpenChange={(open) => !open && setConfirmation(null)}
        title={t('Confirm the USDT withdrawal')}
        desc={
          <div className='space-y-2 text-sm'>
            <p>
              {usdtNetworkLabel(network)} ·{' '}
              <span className='font-mono break-all'>{address}</span>
            </p>
            <p data-testid='usdt-net'>
              {t('Network fee {{fee}} USDT, you receive {{net}} USDT', {
                fee: feeDisplay,
                net: netDisplay,
              })}
            </p>
            <p className='text-destructive'>
              {t('A wrong network or address cannot be recovered.')}
            </p>
          </div>
        }
        confirmText={t('Confirm')}
        isLoading={submit.isPending}
        handleConfirm={() => {
          if (confirmation?.draft !== draft || target !== 'usdt' || error) {
            return
          }
          setConfirmation(null)
          submit.mutate({ expectedRate: '', draft })
        }}
      />
      <ConfirmDialog
        open={isAlipay && confirmation?.draft === draft && !error}
        onOpenChange={(open) => !open && setConfirmation(null)}
        title={t('Confirm the Alipay withdrawal')}
        desc={
          <div className='space-y-2 text-sm'>
            <p className='tabular-nums'>
              {formatUsd(Number(formatUsdUnits(amountUnits ?? 0n)), locale)} ·{' '}
              {t('1 USD = {{rate}} CNY', { rate: cnyRate })}
            </p>
            <p data-testid='alipay-cny' className='font-medium tabular-nums'>
              {t('You receive ¥{{cny}}', { cny: cnyAmount || '0.00' })}
            </p>
            <p className='break-all'>
              {[payee.trim(), alipayAccount.trim()].filter(Boolean).join(' · ')}
            </p>
            <p className='text-destructive'>
              {t(
                'Double-check the payee name and Alipay account before submitting.'
              )}
            </p>
          </div>
        }
        confirmText={t('Confirm')}
        isLoading={submit.isPending}
        handleConfirm={() => {
          if (confirmation?.draft !== draft || !isAlipay || error) return
          setConfirmation(null)
          submit.mutate({ expectedRate: cnyRate, draft })
        }}
      />
      <ConfirmDialog
        open={isAlipay && rateChange?.draft === draft && !error}
        onOpenChange={(open) => !open && setRateChange(null)}
        title={t('The exchange rate has changed')}
        desc={
          rateChange ? (
            <p className='text-sm' data-testid='rate-change'>
              {t('New rate 1 USD = {{rate}} CNY, you receive ¥{{cny}}.', {
                rate: rateChange.rate,
                cny: rateChange.cnyAmount,
              })}
            </p>
          ) : (
            ''
          )
        }
        confirmText={t('Submit at the new rate')}
        isLoading={submit.isPending}
        handleConfirm={() => {
          if (rateChange?.draft !== draft || !isAlipay || error) return
          setCnyRate(rateChange.rate)
          setRateChange(null)
          submit.mutate({ expectedRate: rateChange.rate, draft })
        }}
      />
    </Sheet>
  )
}
