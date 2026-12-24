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
import { Link } from '@tanstack/react-router'
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ImagePreviewDialog } from '@/components/image-preview-dialog'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { WithdrawalQrThumbnail } from '@/components/withdrawal-proof-cell'
import { useWithdrawalIntent } from '@/features/referral/shared/use-withdrawal-intent'
import { WithdrawalRecovery } from '@/features/referral/shared/withdrawal-recovery'
import { siteWithdrawalStatusLabel } from '@/features/reseller/shared/site-wallet-labels'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { handleServerError } from '@/lib/handle-server-error'
import { isPositiveDecimalUsd, parseUsdUnits } from '@/lib/money-bigint'
import {
  ADDRESS_HINTS,
  isValidUsdtAddress,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'

import {
  cancelSiteWithdrawal,
  createSiteWithdrawal,
  getSiteWithdrawalQuote,
  getSiteWithdrawals,
  getSiteWithdrawRules,
  OWNER_PAGE_SIZE,
  siteOwnerKeys,
  type SiteWithdrawal,
} from '../api'
import { useOwnerEarnings } from '../hooks/use-owner-earnings'
import { useOwnerWithdrawalRecipient } from '../hooks/use-owner-withdrawal-recipient'
import { EarningsBalanceSummary } from './earnings-balance-summary'
import { useOwnerVerification } from './owner-verification-context'

const WITHDRAWAL_METHOD = 'usdt' as const

function withdrawalMethodLabel(
  method: string,
  t: (key: string) => string
): string {
  switch (method) {
    case 'alipay':
      return t('Alipay')
    case 'wxpay':
      return t('WeChat Pay')
    case 'usdt':
      return 'USDT'
    default:
      return method
  }
}

/** Owner request against the site earnings wallet. Amounts come from Root rules, not from this page. */
export function WithdrawalPanel({
  siteId,
  activeSiteId,
}: {
  siteId?: number
  activeSiteId?: number
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const owner = useOwnerVerification()
  const earnings = useOwnerEarnings(siteId)
  const rules = useAuthQuery({
    queryKey: siteOwnerKeys.list('withdraw-rules', { siteId }),
    queryFn: () => getSiteWithdrawRules(siteId),
  })
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [number, setNumber] = useState('')
  const list = useAuthQuery({
    queryKey: siteOwnerKeys.list('withdrawals', {
      siteId,
      page,
      status,
      number,
    }),
    queryFn: () => getSiteWithdrawals(siteId, page, status, number),
  })
  const [amount, setAmount] = useState('')
  const { networks, network, selectNetwork, accountNo, setAccountNo } =
    useOwnerWithdrawalRecipient(rules.data?.networks)
  const fee = (network && rules.data?.usdt_network_fees?.[network]) || '0'
  const [confirmedQuote, setConfirmedQuote] = useState('')
  const [previewQrUrl, setPreviewQrUrl] = useState<string | null>(null)
  const originalSite = siteId ?? activeSiteId ?? 0
  const intent = useWithdrawalIntent(
    '/api/adty/site/withdrawals',
    originalSite,
    Boolean(siteId)
  )

  const trimmedAmount = amount.trim()
  const ordinaryAmountValid = isPositiveDecimalUsd(trimmedAmount, 6)
  const exactAmount = parseUsdUnits(trimmedAmount)
  const fullArchivedBalance =
    Boolean(siteId) &&
    exactAmount !== null &&
    exactAmount > 0n &&
    exactAmount === parseUsdUnits(earnings.data?.balances.available_usd)
  const amountValid = ordinaryAmountValid || fullArchivedBalance
  const quote = useAuthQuery({
    queryKey: siteOwnerKeys.list('withdrawal-quote', {
      siteId,
      amount: trimmedAmount,
      method: WITHDRAWAL_METHOD,
      network,
      fee,
    }),
    enabled: Boolean(rules.data?.configured) && !!network && amountValid,
    retry: false,
    queryFn: () =>
      getSiteWithdrawalQuote(trimmedAmount, WITHDRAWAL_METHOD, network, siteId),
  })
  const quoteUsable =
    amountValid && (ordinaryAmountValid || quote.data?.final === true)
  const amountInvalid = trimmedAmount !== '' && !amountValid
  const quoteSignature =
    quote.data && quoteUsable
      ? JSON.stringify([
          originalSite,
          trimmedAmount,
          WITHDRAWAL_METHOD,
          network,
          quote.data.fee_usd,
          quote.data.payout_amount,
        ])
      : ''
  const confirmed =
    !!network && !!quoteSignature && confirmedQuote === quoteSignature
  const confirmationSignal = useRef<AbortSignal | null>(null)
  useLayoutEffect(() => {
    const controller = new AbortController()
    confirmationSignal.current = controller.signal
    return () => controller.abort()
  }, [quoteSignature, accountNo, confirmed])
  const reset = () => {
    setConfirmedQuote('')
    setAmount('')
    setAccountNo('')
  }
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    void invalidateSidebarBadges(queryClient)
  }

  const submit = useMutation({
    mutationFn: async () => {
      if (!network || !confirmed || !quote.data) {
        throw new Error(
          t('Withdrawal quote changed. Confirm the updated amount.')
        )
      }
      if (!quoteUsable) {
        throw new Error(t('Enter a positive USD amount'))
      }
      const payload = {
        amount_usd: trimmedAmount,
        method: WITHDRAWAL_METHOD,
        network,
        account_no: accountNo.trim(),
        account_name: '',
        qr_image_url: '',
        expected_payout: quote.data.payout_amount,
        expected_fee: quote.data.fee_usd,
      }
      const hadSaved = Boolean(intent.saved)
      const signal = confirmationSignal.current
      const key = await intent.prepare({
        amount: trimmedAmount,
        method: WITHDRAWAL_METHOD,
        quote: quoteSignature,
      })
      if (!key || signal?.aborted) return false
      const proof = await owner.verify('withdrawal.create', originalSite, {
        amount_usd: payload.amount_usd,
        method: payload.method,
        network: payload.network,
        account_no: payload.account_no,
        account_name: payload.account_name,
        qr_image_url: '',
        expected_payout: payload.expected_payout,
        expected_fee: payload.expected_fee,
        idempotency_key: key,
      })
      if (signal?.aborted) return false
      if (!proof) {
        if (!hadSaved) intent.clear(key)
        return false
      }
      const row = await createSiteWithdrawal(
        { ...payload, site_id: originalSite, idempotencyKey: key },
        siteId,
        proof
      )
      intent.accept(key, row.id)
      return true
    },
    onSuccess: (submitted) => {
      if (!submitted) return
      toast.success(t('Withdrawal submitted'))
      reset()
      refresh()
    },
    onError: (err) => {
      handleServerError(err)
      setConfirmedQuote('')
      void quote.refetch()
      void rules.refetch()
    },
  })
  const cancel = useMutation({
    mutationFn: (id: number) => cancelSiteWithdrawal(id, siteId),
    onSuccess: () => {
      toast.success(t('Withdrawal cancelled'))
      refresh()
    },
    onError: (err) => handleServerError(err),
  })

  const configured = rules.data?.configured === true && networks.length > 0
  const trimmedAddress = accountNo.trim()
  const addressValid =
    !!network &&
    trimmedAddress !== '' &&
    isValidUsdtAddress(network, trimmedAddress)
  const addressInvalid = trimmedAddress !== '' && !addressValid
  const payeeReady = addressValid
  const historyRows = list.data?.items ?? []

  return (
    <div className='flex flex-col gap-8'>
      <SettingsSection
        title={t('Earnings wallet withdrawal')}
        description={[
          t(
            'This request freezes available funds in the site earnings wallet.'
          ),
          t(
            'Customer invite commission withdrawals are reviewed on the Withdrawals tab under Promotion Management.'
          ),
          t('Invite commission holds are not available for this withdrawal.'),
        ].join(' ')}
        bodyClassName='flex flex-col gap-4'
      >
        {earnings.data && (
          <EarningsBalanceSummary balances={earnings.data.balances} />
        )}
        {earnings.isError && (
          <ErrorState onRetry={() => void earnings.refetch()} />
        )}
        {!siteId && (
          <p className='text-muted-foreground text-xs'>
            <Link
              to='/site-owner/$section'
              params={{ section: 'commissions' }}
              className='text-primary inline-flex items-center gap-1 font-medium hover:underline'
            >
              {t('Go to Promotion Management')}
            </Link>
          </p>
        )}
        {rules.isError && (
          <p className='text-destructive text-sm'>
            {t('Could not load withdrawal rules')}
          </p>
        )}
        {rules.data && !configured && (
          <p className='text-muted-foreground text-sm'>
            {rules.data.configured
              ? t('No USDT withdrawal networks are enabled.')
              : t('Withdrawal rules are not set')}
          </p>
        )}
        <WithdrawalRecovery
          intent={intent}
          busy={submit.isPending}
          onReset={reset}
          onRecovered={refresh}
        />
        {configured && !intent.saved?.accepted && (
          <form
            className='flex flex-col gap-4'
            onChange={(event) => {
              if (
                !(
                  event.target instanceof HTMLInputElement &&
                  event.target.type === 'checkbox'
                )
              ) {
                setConfirmedQuote('')
              }
            }}
            onSubmit={(event) => {
              event.preventDefault()
              if (!confirmed || !quote.data || !payeeReady) return
              submit.mutate()
            }}
          >
            <p className='text-muted-foreground text-sm tabular-nums'>
              {network
                ? t('Minimum {{min}} USD. Network fee {{fee}} USDT.', {
                    min: rules.data?.min_usd,
                    fee: quote.data?.fee_usd ?? fee,
                  })
                : t('Minimum {{min}} USD', { min: rules.data?.min_usd })}{' '}
              {t('Each USD after fees pays 1 USDT.')}
            </p>
            {siteId && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'After the site is closed, the full remaining earnings balance may be withdrawn below the minimum if the payout after fees is positive.'
                )}
              </p>
            )}
            <div className='grid max-w-2xl gap-4 sm:grid-cols-2'>
              <div className='flex flex-col gap-2'>
                <Label htmlFor='withdraw-amount'>{t('Amount USD')}</Label>
                <Input
                  id='withdraw-amount'
                  inputMode='decimal'
                  value={amount}
                  aria-invalid={amountInvalid || undefined}
                  onChange={(event) => setAmount(event.target.value)}
                  required
                />
                {amountInvalid && (
                  <p className='text-destructive text-xs' role='alert'>
                    {isPositiveDecimalUsd(trimmedAmount)
                      ? t('Amount can have at most 6 decimal places')
                      : t('Enter a positive USD amount')}
                  </p>
                )}
              </div>
              <div className='flex flex-col gap-2'>
                <Label htmlFor='withdraw-network'>{t('Network')}</Label>
                <NativeSelect
                  id='withdraw-network'
                  value={network}
                  onChange={(event) =>
                    selectNetwork(event.target.value as UsdtNetwork)
                  }
                >
                  {!network && (
                    <NativeSelectOption value='' disabled>
                      {t('Choose a network')}
                    </NativeSelectOption>
                  )}
                  {networks.map((item) => (
                    <NativeSelectOption key={item} value={item}>
                      {`USDT (${usdtNetworkLabel(item)})`}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
              <div className='flex flex-col gap-2 sm:col-span-2'>
                <Label htmlFor='withdraw-account'>{t('USDT address')}</Label>
                <Input
                  id='withdraw-account'
                  className='font-mono'
                  value={accountNo}
                  disabled={!network}
                  placeholder={network ? t(ADDRESS_HINTS[network]) : undefined}
                  aria-invalid={addressInvalid}
                  onChange={(event) => setAccountNo(event.target.value)}
                  required
                />
                {addressInvalid && network ? (
                  <p className='text-destructive text-xs' role='alert'>
                    {t('The address does not match the {{network}} network', {
                      network: usdtNetworkLabel(network),
                    })}
                  </p>
                ) : (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'TRC20 addresses start with T; BEP20, Polygon, and X Layer addresses start with 0x.'
                    )}
                  </p>
                )}
              </div>
            </div>
            {quote.data && quoteUsable && (
              <p className='text-sm tabular-nums'>
                {quote.data.final && (
                  <span className='mr-2'>{t('Final earnings clearance')}</span>
                )}
                <span className='text-dim'>{t('Payout amount')}</span>{' '}
                <span className='font-display text-lg font-extrabold tracking-[-0.02em]'>
                  {quote.data.payout_amount} USDT
                </span>
              </p>
            )}
            {quote.isError && (
              <ErrorState onRetry={() => void quote.refetch()} />
            )}
            <label className='flex items-start gap-2 text-sm'>
              <input
                type='checkbox'
                className='mt-1'
                checked={confirmed}
                disabled={!payeeReady || !quoteSignature || submit.isPending}
                onChange={(event) =>
                  setConfirmedQuote(event.target.checked ? quoteSignature : '')
                }
              />
              <span>
                {t(
                  'I confirm the payee details before this request is frozen.'
                )}{' '}
                <span className='text-muted-foreground'>
                  {t('A wrong network or address cannot be recovered.')}
                </span>
              </span>
            </label>
            <div>
              <Button
                variant='brand'
                type='submit'
                disabled={
                  !confirmed || !quote.data || !payeeReady || submit.isPending
                }
              >
                {t('Submit withdrawal')}
              </Button>
            </div>
          </form>
        )}
      </SettingsSection>
      <ContentSection
        title={t('Withdrawal history')}
        actions={
          <>
            <Input
              id='withdraw-number'
              aria-label={t('Order number')}
              placeholder={t('Order number')}
              className='w-52'
              value={number}
              onChange={(event) => {
                setNumber(event.target.value)
                setPage(1)
              }}
            />
            <NativeSelect
              id='withdraw-status-filter'
              aria-label={t('Status')}
              value={status}
              onChange={(event) => {
                setStatus(event.target.value)
                setPage(1)
              }}
            >
              <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
              {['pending', 'paying', 'paid', 'rejected', 'cancelled'].map(
                (item) => (
                  <NativeSelectOption key={item} value={item}>
                    {siteWithdrawalStatusLabel(t, item)}
                  </NativeSelectOption>
                )
              )}
            </NativeSelect>
          </>
        }
      >
        {list.isPending && <LoadingState />}
        {list.isError && <ErrorState onRetry={() => void list.refetch()} />}
        {list.isSuccess && (
          <StaticDataTable
            tableClassName='min-w-[700px]'
            tableProps={{ 'aria-label': t('Withdrawal history') }}
            data={historyRows}
            getRowKey={(row: SiteWithdrawal) => String(row.id)}
            emptyContent={
              <EmptyState
                className='min-h-24'
                title={t('No withdrawals yet')}
              />
            }
            columns={[
              {
                id: 'order',
                header: t('Order number'),
                cell: (row: SiteWithdrawal) => (
                  <span className='font-mono text-xs'>WD-SITE-{row.id}</span>
                ),
              },
              {
                id: 'amount',
                header: t('Amount'),
                cell: (row: SiteWithdrawal) => (
                  <div className='flex flex-col tabular-nums'>
                    <span>{row.amount_usd} USD</span>
                    <span className='text-muted-foreground text-xs'>
                      {row.payout_amount} {row.payout_currency}
                    </span>
                  </div>
                ),
              },
              {
                id: 'payee',
                header: t('Payee'),
                cell: (row: SiteWithdrawal) => (
                  <div className='flex items-center gap-2'>
                    <WithdrawalQrThumbnail
                      url={row.qr_image_url}
                      sizeClassName='h-12 w-12'
                      onPreview={setPreviewQrUrl}
                    />
                    <div className='flex flex-col text-xs'>
                      <span className='font-medium'>
                        {withdrawalMethodLabel(row.method, t)}
                        {row.method === 'usdt' && row.network
                          ? ` (${usdtNetworkLabel(row.network)})`
                          : ''}
                      </span>
                      {row.account_no && (
                        <span className='font-mono break-all'>
                          {row.account_no}
                        </span>
                      )}
                      {row.account_name && (
                        <span className='text-muted-foreground'>
                          {row.account_name}
                        </span>
                      )}
                    </div>
                  </div>
                ),
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row: SiteWithdrawal) => (
                  <span className='block max-w-52 whitespace-normal'>
                    {siteWithdrawalStatusLabel(t, row.status, row.attempt_open)}
                  </span>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row: SiteWithdrawal) =>
                  row.status === 'pending' && !row.attempt_open ? (
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      disabled={cancel.isPending}
                      onClick={() => cancel.mutate(row.id)}
                    >
                      {t('Cancel')}
                    </Button>
                  ) : (
                    '—'
                  ),
              },
            ]}
          />
        )}
        {list.data && (
          <PageSwitcher
            page={page}
            pageSize={OWNER_PAGE_SIZE}
            total={list.data.total}
            onPageChange={setPage}
          />
        )}
      </ContentSection>
      <ImagePreviewDialog
        open={previewQrUrl !== null}
        onOpenChange={(open) => {
          if (!open) setPreviewQrUrl(null)
        }}
        src={previewQrUrl}
        title={t('Payment QR code')}
      />
    </div>
  )
}
