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
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection, SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { RechargeAudit } from '@/features/payment-admin/audit'
import { siteWithdrawalStatusLabel } from '@/features/reseller/shared/site-wallet-labels'
import { SiteWalletLedger } from '@/features/reseller/shared/site-wallet-ledger'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import { formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import {
  getServerErrorSources,
  getServerErrorStatus,
} from '@/lib/server-error-message'
import {
  ADDRESS_HINTS,
  isValidUsdtAddress,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'

import {
  cancelSiteMarginRefund,
  createSiteMarginRefund,
  getArchivedOwnerWallets,
  getArchivedSites,
  getArchivedWebsiteDomains,
  getOwnerWalletLedger,
  getSiteMarginRefunds,
  getSiteWithdrawRules,
  OWNER_PAGE_SIZE,
  removeArchivedDomain,
  siteOwnerKeys,
} from '../api'
import { useOwnerEarnings } from '../hooks/use-owner-earnings'
import { useOwnerWithdrawalRecipient } from '../hooks/use-owner-withdrawal-recipient'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import { earningKindLabel } from '../lib/site-owner'
import { EarningsBalanceSummary } from './earnings-balance-summary'
import { useOwnerVerification } from './owner-verification-context'
import { SettlementSheetPanel } from './settlement-sheet-panel'
import { WithdrawalPanel } from './withdrawal-panel'

function ArchiveLedger({ siteId }: { siteId: number }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const earnings = useOwnerEarnings(siteId, page)
  const data = earnings.data
  if (!data) {
    return earnings.isError ? (
      <ErrorState onRetry={() => void earnings.refetch()} />
    ) : (
      <LoadingState />
    )
  }
  return (
    <ContentSection title={`${t('Earnings')} (USD)`}>
      <div className='space-y-4'>
        <EarningsBalanceSummary
          balances={data.balances}
          extraItems={[
            {
              label: t('Frozen'),
              value: data.balances.requires_review
                ? '—'
                : data.balances.frozen_usd,
            },
            { label: t('Withdrawn'), value: data.balances.withdrawn_usd },
          ]}
        />
        <StaticDataTable
          data={data.page.items ?? []}
          getRowKey={(row) => row.id}
          emptyContent={t('No data yet')}
          columns={[
            {
              id: 'date',
              header: t('Date'),
              cellClassName: 'tabular-nums',
              cell: (row) => row.day,
            },
            {
              id: 'type',
              header: t('Type'),
              cell: (row) => earningKindLabel(t, row.kind),
            },
            {
              id: 'earning',
              header: `${t('Earnings')} (USD)`,
              className: 'text-right',
              cellClassName: 'text-right tabular-nums',
              cell: (row) => row.earning_usd,
            },
          ]}
        />
        <PageSwitcher
          page={page}
          pageSize={OWNER_PAGE_SIZE}
          total={data.page.total}
          onPageChange={setPage}
        />
      </div>
    </ContentSection>
  )
}

function ArchivedDomains({ siteId }: { siteId: number }) {
  const { t } = useTranslation()
  const domains = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-domains', { siteId }),
    queryFn: () => getArchivedWebsiteDomains(siteId),
  })
  const remove = useVerifiedOwnerMutation<number>({
    action: 'domain.delete',
    target: (id) => id,
    run: (id, proof) => removeArchivedDomain(siteId, id, proof),
    successMessage: t('Deleted successfully'),
  })
  if (domains.isError) {
    return <ErrorState onRetry={() => void domains.refetch()} />
  }
  if (!domains.data?.length) return null
  return (
    <ContentSection title={t('Custom domains')}>
      <ul className='divide-y rounded-lg border'>
        {domains.data.map((domain) => (
          <li
            key={domain.id}
            className='flex flex-wrap items-center justify-between gap-3 px-4 py-3'
          >
            <span className='font-mono text-sm break-all'>
              {domain.hostname}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={remove.isPending}
              onClick={() => remove.mutate(domain.id)}
            >
              {t('Remove domain')}
            </Button>
          </li>
        ))}
      </ul>
    </ContentSection>
  )
}

function ArchivedMarginRefundPanel({ siteId }: { siteId: number }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const owner = useOwnerVerification()
  const [confirmedQuote, setConfirmedQuote] = useState('')
  const [page, setPage] = useState(1)
  const refundIntentRef = useRef<{ signature: string; key: string } | null>(
    null
  )

  const wallets = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-wallets', { siteId }),
    queryFn: () => getArchivedOwnerWallets(siteId),
    refetchInterval: (query) => {
      const margin = query.state.data?.find(
        (wallet) => wallet.kind === 'margin'
      )
      if (margin?.pending_gift_reserve) return 30_000
      const release = margin?.full_refund_available_at
      if (!release) return false
      const remaining = release * 1000 - Date.now()
      return remaining > 0 && remaining <= 86_400_000 ? remaining : 30_000
    },
  })
  const rules = useAuthQuery({
    queryKey: siteOwnerKeys.list('withdraw-rules', { siteId }),
    queryFn: () => getSiteWithdrawRules(siteId),
  })
  const refunds = useAuthQuery({
    queryKey: siteOwnerKeys.list('margin-refunds', { siteId, page }),
    queryFn: () => getSiteMarginRefunds(siteId, page),
  })

  const marginWallet = wallets.data?.find((w) => w.kind === 'margin')
  const balanceUnits = parseUsdUnits(marginWallet?.balance ?? '0') ?? 0n
  const frozenUnits = parseUsdUnits(marginWallet?.frozen_usd ?? '0') ?? 0n
  const excessFrozenUnits =
    parseUsdUnits(marginWallet?.excess_frozen_usd ?? '0') ?? 0n
  const totalFrozenUnits = frozenUnits + excessFrozenUnits
  const refundAt = marginWallet?.full_refund_available_at
  const hasRefundableMargin =
    balanceUnits > 0n &&
    totalFrozenUnits === 0n &&
    !refundAt &&
    !marginWallet?.pending_gift_reserve
  const { networks, network, selectNetwork, accountNo, setAccountNo } =
    useOwnerWithdrawalRecipient(rules.data?.networks)
  const fee = (network && rules.data?.usdt_network_fees?.[network]) || '0'
  const feeUnits = parseUsdUnits(fee, { allowNegative: false })
  // Wallets use eight decimals. A final full refund pays the net rounded UP to six decimals
  // (the platform funds the sub-micro difference), so the owner is never short-paid.
  const netUnits = feeUnits === null ? 0n : balanceUnits - feeUnits
  const payoutUnits = netUnits > 0n ? ((netUnits + 99n) / 100n) * 100n : 0n
  const payout =
    rules.data?.configured && network && payoutUnits > 0n
      ? formatUsdUnits(payoutUnits)
      : ''
  const canUseAnotherNetwork =
    !payout &&
    networks.some((alternative) => {
      const alternativeFee = parseUsdUnits(
        rules.data?.usdt_network_fees?.[alternative] || '0'
      )
      // Any positive net amount rounds up to a payable micro-USDT.
      return alternativeFee !== null && balanceUnits - alternativeFee > 0n
    })
  const trimmedAddress = accountNo.trim()
  const addressValid =
    !!network &&
    trimmedAddress !== '' &&
    isValidUsdtAddress(network, trimmedAddress)
  const addressInvalid = trimmedAddress !== '' && !addressValid
  const amountUsd = marginWallet?.balance ?? '0'
  const signature = JSON.stringify([
    siteId,
    amountUsd,
    network,
    trimmedAddress,
    fee,
    payout,
  ])
  const confirmed = addressValid && !!payout && confirmedQuote === signature
  // A verification dialog may finish after its quote or site has changed.
  useLayoutEffect(() => {
    return () => {
      refundIntentRef.current = null
    }
  }, [signature, hasRefundableMargin, wallets.isError, rules.isError])

  const submitRefund = useMutation({
    mutationFn: async () => {
      if (
        !network ||
        !confirmed ||
        !hasRefundableMargin ||
        rules.isError ||
        wallets.isError
      ) {
        throw new Error(
          t('Withdrawal quote changed. Confirm the updated amount.')
        )
      }
      if (refundIntentRef.current?.signature !== signature) {
        refundIntentRef.current = {
          signature,
          key: createIdempotencyKey('margin-refund'),
        }
      }
      const idempotencyKey = refundIntentRef.current.key
      const proof = await owner.verify('margin_refund.create', siteId, {
        amount_usd: amountUsd,
        method: 'usdt',
        network,
        account_no: trimmedAddress,
        account_name: '',
        qr_image_url: '',
        expected_payout: payout,
        expected_fee: fee,
        idempotency_key: idempotencyKey,
      })
      if (!proof || refundIntentRef.current?.key !== idempotencyKey) {
        return false
      }
      await createSiteMarginRefund(
        {
          site_id: siteId,
          amount_usd: amountUsd,
          method: 'usdt',
          network,
          account_no: trimmedAddress,
          expected_payout: payout,
          expected_fee: fee,
          idempotencyKey,
        },
        siteId,
        proof
      )
      return true
    },
    onSuccess: (submitted) => {
      if (!submitted) return
      refundIntentRef.current = null
      setAccountNo('')
      setConfirmedQuote('')
      toast.success(t('Margin refund request submitted'))
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
    onError: async (err) => {
      const isQuoteChanged = getServerErrorSources(err).some(
        (source) => source.code === 'quote_changed'
      )
      if (isQuoteChanged || getServerErrorStatus(err) === 409) {
        refundIntentRef.current = null
      }
      if (isQuoteChanged) {
        setConfirmedQuote('')
        await Promise.all([wallets.refetch(), rules.refetch()])
      }
      handleServerError(err)
    },
  })

  const cancelRefund = useMutation({
    mutationFn: (id: number) => cancelSiteMarginRefund(id, siteId),
    onSuccess: () => {
      toast.success(t('Margin refund cancelled'))
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  const items = refunds.data?.items ?? []

  return (
    <SettingsSection
      title={t('Full margin refund (USDT)')}
      description={t(
        'Archived sites can request a one-shot full USDT refund of the remaining available margin balance.'
      )}
      bodyClassName='flex flex-col gap-4'
    >
      <div className='bg-muted/40 flex flex-wrap gap-6 rounded-lg border px-4 py-3 text-sm tabular-nums'>
        <div>
          <span className='text-muted-foreground text-xs'>
            {t('Margin balance')}
          </span>
          <p className='font-semibold'>{marginWallet?.balance ?? '0'} USD</p>
        </div>
        <div>
          <span className='text-muted-foreground text-xs'>{t('Frozen')}</span>
          <p className='font-semibold'>
            {formatUsdUnits(totalFrozenUnits)} USD
          </p>
        </div>
      </div>

      {balanceUnits > 0n && totalFrozenUnits > 0n && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Margin wallet still has frozen funds; wait until all freezes are released'
          )}
        </p>
      )}
      {marginWallet?.pending_gift_reserve && balanceUnits > 0n && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'Wait for pending top-up gift reservations to clear before requesting a full margin refund.'
          )}
        </p>
      )}
      {!!refundAt && balanceUnits > 0n && (
        <p className='text-muted-foreground text-sm'>
          {t('Full margin refund available after {{time}}.', {
            time: formatTimestamp(refundAt),
          })}
        </p>
      )}
      {(wallets.isError || rules.isError) && (
        <ErrorState
          onRetry={() => {
            void wallets.refetch()
            void rules.refetch()
          }}
        />
      )}

      {hasRefundableMargin &&
        rules.data &&
        (!rules.data.configured || networks.length === 0) && (
          <p className='text-muted-foreground text-sm'>
            {rules.data.configured
              ? t('No USDT withdrawal networks are enabled.')
              : t('Withdrawal rules are not set')}
          </p>
        )}
      {hasRefundableMargin && rules.data?.configured && networks.length > 0 && (
        <div className='grid max-w-2xl gap-3 sm:grid-cols-[12rem_minmax(0,1fr)]'>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor='margin-refund-network'>{t('USDT network')}</Label>
            <NativeSelect
              id='margin-refund-network'
              value={network ?? ''}
              disabled={submitRefund.isPending}
              onChange={(event) => {
                setConfirmedQuote('')
                selectNetwork(event.target.value as UsdtNetwork)
              }}
            >
              {!network && (
                <NativeSelectOption value='' disabled>
                  {t('Choose a network')}
                </NativeSelectOption>
              )}
              {networks.map((net) => (
                <NativeSelectOption key={net} value={net}>
                  {usdtNetworkLabel(net)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor='margin-refund-address'>{t('USDT address')}</Label>
            <Input
              id='margin-refund-address'
              value={accountNo}
              placeholder={network ? t(ADDRESS_HINTS[network]) : undefined}
              aria-invalid={addressInvalid}
              disabled={submitRefund.isPending || !network}
              onChange={(event) => {
                setConfirmedQuote('')
                setAccountNo(event.target.value)
              }}
            />
            {addressInvalid && (
              <p role='alert' className='text-destructive text-xs'>
                {t('Enter a valid USDT address for the selected network')}
              </p>
            )}
          </div>
          {network && (
            <p className='text-sm tabular-nums sm:col-span-2'>
              {t('Withdrawal fee')} {fee} USDT
              {payout && (
                <>
                  {' '}
                  · {t('Payout amount')} <strong>{payout} USDT</strong>
                </>
              )}
            </p>
          )}
          {network && !payout && (
            <div
              role='status'
              className='text-muted-foreground text-sm sm:col-span-2'
            >
              <p>
                {feeUnits !== null && balanceUnits <= feeUnits
                  ? t('The amount must be larger than the withdrawal fee')
                  : t('The payout amount is too small')}
              </p>
              {canUseAnotherNetwork && (
                <p>{t('Choose a network with a lower fee.')}</p>
              )}
            </div>
          )}
          <label className='flex items-start gap-2 text-sm sm:col-span-2'>
            <input
              type='checkbox'
              className='mt-1'
              checked={confirmed}
              disabled={
                !addressValid ||
                !payout ||
                submitRefund.isPending ||
                wallets.isError ||
                rules.isError
              }
              onChange={(event) =>
                setConfirmedQuote(event.target.checked ? signature : '')
              }
            />
            {t('I confirm the payee details before this request is frozen.')}
          </label>
          <div className='sm:col-span-2'>
            <Button
              type='button'
              variant='brand'
              disabled={
                submitRefund.isPending ||
                !confirmed ||
                wallets.isError ||
                rules.isError
              }
              onClick={() => submitRefund.mutate()}
            >
              {t('Request full USDT margin refund')}
            </Button>
          </div>
        </div>
      )}

      {items.length > 0 && (
        <>
          <StaticDataTable
            data={items}
            getRowKey={(row) => row.id}
            emptyContent={t('No data yet')}
            columns={[
              {
                id: 'amount',
                header: `${t('Amount')} (USD)`,
                cellClassName: 'tabular-nums',
                cell: (row) => row.amount_usd,
              },
              {
                id: 'network',
                header: t('Network'),
                cell: (row) => row.network,
              },
              {
                id: 'address',
                header: t('Address'),
                cellClassName: 'font-mono text-xs break-all',
                cell: (row) => row.account_no ?? '—',
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => (
                  <span className='block max-w-52 whitespace-normal'>
                    {siteWithdrawalStatusLabel(t, row.status, row.attempt_open)}
                  </span>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                cell: (row) =>
                  row.status === 'pending' && !row.attempt_open ? (
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      disabled={cancelRefund.isPending}
                      onClick={() => cancelRefund.mutate(row.id)}
                    >
                      {t('Cancel')}
                    </Button>
                  ) : (
                    '—'
                  ),
              },
            ]}
          />
          <PageSwitcher
            page={page}
            pageSize={OWNER_PAGE_SIZE}
            total={refunds.data?.total ?? 0}
            onPageChange={setPage}
          />
        </>
      )}
    </SettingsSection>
  )
}

export function ArchivedAccountsPanel() {
  const { t } = useTranslation()
  const [selected, setSelected] = useState(0)
  const sites = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-sites', {}),
    queryFn: getArchivedSites,
  })
  const siteId = selected || sites.data?.[0]?.id
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Historical site accounts')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {sites.isError && <ErrorState onRetry={() => void sites.refetch()} />}
        {sites.isPending && <LoadingState />}
        {sites.data && !sites.data.length && (
          <EmptyState title={t('No data yet')} />
        )}
        {siteId && (
          <div className='flex max-w-4xl flex-col gap-6' key={siteId}>
            <NativeSelect
              aria-label={t('Site')}
              value={String(siteId)}
              onChange={(e) => setSelected(Number(e.target.value))}
            >
              {sites.data?.map((site) => (
                <NativeSelectOption value={site.id} key={site.id}>
                  {site.subdomain}.{site.root_domain}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <ArchivedDomains siteId={siteId} />
            <ArchiveLedger siteId={siteId} />
            <ContentSection title={t('Orders')}>
              <RechargeAudit ownerMode ownerSiteId={siteId} archived />
            </ContentSection>
            <SiteWalletLedger
              label={t('Wallet ledger')}
              kinds={['earnings', 'margin']}
              queryKey={siteOwnerKeys.list('archived-wallet-ledger', {
                siteId,
              })}
              fetchPage={(kind, page, pageSize) =>
                getOwnerWalletLedger(kind, page, pageSize, siteId)
              }
            />
            <ArchivedMarginRefundPanel
              key={`margin-${siteId}`}
              siteId={siteId}
            />
            <WithdrawalPanel key={siteId} siteId={siteId} />
            <SettlementSheetPanel siteId={siteId} />
          </div>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
