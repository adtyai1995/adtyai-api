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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection, SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { RechargeAudit } from '@/features/payment-admin/audit'
import { siteWithdrawalStatusLabel } from '@/features/reseller/shared/site-wallet-labels'
import { SiteWalletLedger } from '@/features/reseller/shared/site-wallet-ledger'
import { useAuthQuery } from '@/hooks/use-auth-query'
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
  USDT_NETWORKS,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'

import {
  cancelSiteMarginRefund,
  createSiteMarginRefund,
  getArchivedOwnerWallets,
  getArchivedSites,
  getArchivedWebsiteDomains,
  getOwnerEarnings,
  getOwnerWalletLedger,
  getSiteMarginRefunds,
  getSiteWithdrawRules,
  OWNER_PAGE_SIZE,
  removeArchivedDomain,
  siteOwnerKeys,
} from '../api'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import { earningKindLabel } from '../lib/site-owner'
import { useOwnerVerification } from './owner-verification-context'
import { SettlementSheetPanel } from './settlement-sheet-panel'
import { WithdrawalPanel } from './withdrawal-panel'

function ArchiveLedger({ siteId }: { siteId: number }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const earnings = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-earnings', { siteId, page }),
    queryFn: () => getOwnerEarnings(page, '', siteId),
  })
  const data = earnings.data
  if (!data) {
    return earnings.isError ? (
      <ErrorState onRetry={() => void earnings.refetch()} />
    ) : (
      <LoadingState />
    )
  }
  const summaryItems = [
    {
      label: t('Pending settlement'),
      value: data.balances.pending_usd,
    },
    {
      label: t('Withdrawable'),
      value: data.balances.requires_review ? '—' : data.balances.available_usd,
    },
    {
      label: t('Frozen'),
      value: data.balances.requires_review ? '—' : data.balances.frozen_usd,
    },
    {
      label: t('Withdrawn'),
      value: data.balances.withdrawn_usd,
    },
  ]
  return (
    <ContentSection title={`${t('Earnings')} (USD)`}>
      <div className='space-y-4'>
        {data.balances.requires_review && (
          <Alert>
            <AlertDescription>
              {t(
                'Contact the platform to reconcile this historical site account'
              )}
            </AlertDescription>
          </Alert>
        )}
        <dl className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
          {summaryItems.map(({ label, value }) => (
            <div
              key={label}
              className='bg-muted/40 rounded-lg border px-4 py-3'
            >
              <dt className='text-muted-foreground text-xs'>{label}</dt>
              <dd className='mt-1 text-base font-semibold tabular-nums'>
                {value}
              </dd>
            </div>
          ))}
        </dl>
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
  const [network, setNetwork] = useState<UsdtNetwork>('TRC20')
  const [accountNo, setAccountNo] = useState('')
  const [page, setPage] = useState(1)
  const refundIntentRef = useRef<{ signature: string; key: string } | null>(
    null
  )

  const wallets = useAuthQuery({
    queryKey: siteOwnerKeys.list('archived-wallets', { siteId }),
    queryFn: () => getArchivedOwnerWallets(siteId),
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
  const hasRefundableMargin = balanceUnits > 0n && totalFrozenUnits === 0n
  const rate = rules.data?.usdt_usd_rate ?? ''
  const trimmedAddress = accountNo.trim()
  const addressValid =
    trimmedAddress !== '' && isValidUsdtAddress(network, trimmedAddress)
  const addressInvalid = trimmedAddress !== '' && !addressValid

  const submitRefund = useMutation({
    mutationFn: async () => {
      if (!rate) throw new Error(t('Withdrawal rules are not set'))
      const amountUsd = marginWallet?.balance ?? '0'
      const signature = JSON.stringify({
        site_id: siteId,
        amount_usd: amountUsd,
        method: 'usdt',
        network,
        account_no: trimmedAddress,
        expected_rate: rate,
      })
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
        expected_rate: rate,
        idempotency_key: idempotencyKey,
      })
      if (!proof) return false
      await createSiteMarginRefund(
        {
          site_id: siteId,
          amount_usd: amountUsd,
          method: 'usdt',
          network,
          account_no: trimmedAddress,
          expected_rate: rate,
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
      toast.success(t('Margin refund request submitted'))
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
    onError: (err) => {
      const isRateChanged = getServerErrorSources(err).some(
        (source) => source.code === 'rate_changed'
      )
      if (isRateChanged || getServerErrorStatus(err) === 409) {
        refundIntentRef.current = null
      }
      if (isRateChanged) {
        void rules.refetch()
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

      {hasRefundableMargin && (
        <div className='grid max-w-2xl gap-3 sm:grid-cols-[12rem_minmax(0,1fr)]'>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor='margin-refund-network'>{t('USDT network')}</Label>
            <NativeSelect
              id='margin-refund-network'
              value={network}
              disabled={submitRefund.isPending}
              onChange={(event) =>
                setNetwork(event.target.value as UsdtNetwork)
              }
            >
              {USDT_NETWORKS.map((net) => (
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
              placeholder={t(ADDRESS_HINTS[network])}
              aria-invalid={addressInvalid}
              disabled={submitRefund.isPending}
              onChange={(event) => setAccountNo(event.target.value)}
            />
            {addressInvalid && (
              <p role='alert' className='text-destructive text-xs'>
                {t('Enter a valid USDT address for the selected network')}
              </p>
            )}
          </div>
          <div className='sm:col-span-2'>
            <Button
              type='button'
              variant='brand'
              disabled={
                submitRefund.isPending ||
                !rules.data?.configured ||
                !addressValid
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
                cell: (row) => siteWithdrawalStatusLabel(t, row.status),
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
