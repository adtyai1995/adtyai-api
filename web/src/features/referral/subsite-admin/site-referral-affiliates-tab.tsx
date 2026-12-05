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
import {
  keepPreviousData,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { ReferralAffiliateStateBadges } from '@/features/referral/shared/referral-affiliate-state'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import { OWNER_PAGE_SIZE, siteOwnerKeys } from '@/lib/adty-query-keys'
import { formatNumber } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'

import {
  getOwnerSiteReferralAffiliates,
  updateOwnerSiteReferralAffiliate,
  type SiteReferralAffiliateAction,
  type SiteReferralAffiliateItem,
} from './api'
import { MAX_SITE_REFERRAL_RATE_PERCENT } from './site-referral-helpers'
import { SiteManualBindingsCard } from './site-referral-manual-bindings'

export function SiteAffiliatesTab(props: {
  siteId?: number
  closing?: boolean
  onViewCommissions: (affiliate: SiteReferralAffiliateItem) => void
}) {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const closing = Boolean(props.closing)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [page, setPage] = useState(1)
  const [keyword, setKeyword] = useState('')
  const [search, setSearch] = useState('')
  const [editing, setEditing] = useState<SiteReferralAffiliateItem | null>(null)
  const [rate, setRate] = useState('')
  const [reason, setReason] = useState('')

  const openEditing = (row: SiteReferralAffiliateItem) => {
    setEditing(row)
    setRate(
      row.rate_override === null || row.rate_override === undefined
        ? ''
        : String(row.rate_override)
    )
    setReason('')
  }

  const closeEditing = () => {
    setEditing(null)
    setRate('')
    setReason('')
  }

  const query = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral-affiliates', {
      page,
      search,
    }),
    queryFn: () =>
      getOwnerSiteReferralAffiliates(page, OWNER_PAGE_SIZE, search),
    placeholderData: keepPreviousData,
  })

  const trimmedRate = rate.trim()
  const ownRate = trimmedRate === '' ? null : Number(trimmedRate)
  const rateInvalid =
    ownRate !== null &&
    (!Number.isFinite(ownRate) ||
      ownRate < 0 ||
      ownRate > MAX_SITE_REFERRAL_RATE_PERCENT)

  const update = useMutation({
    mutationFn: async (input: {
      affiliate: SiteReferralAffiliateItem
      action: SiteReferralAffiliateAction
    }) => {
      const proof = await verification.requestVerification({
        scope: 'site.owner.manage',
        context: { action: 'referral.config', target: props.siteId ?? 0 },
        title: t('Confirm it is you'),
        description: t(
          'Updating subsite affiliate settings requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await updateOwnerSiteReferralAffiliate(
        input.affiliate.user_id,
        {
          action: input.action,
          rate: input.action === 'rate' ? ownRate : undefined,
          reason: reason.trim(),
        },
        proof.proof_token
      )
      return true
    },
    onSuccess: (submitted) => {
      if (!submitted) return
      toast.success(t('Saved successfully'))
      closeEditing()
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => handleServerError(error),
  })

  const act = (
    affiliate: SiteReferralAffiliateItem,
    action: SiteReferralAffiliateAction
  ) => {
    if (closing || update.isPending) return
    if (action === 'rate' && rateInvalid) return
    update.mutate({ affiliate, action })
  }

  let editingDescription = ''
  if (editing) {
    const identity = formatUserIdentity(editing.user_id, editing.username)
    editingDescription = editing.invite_code
      ? `${identity} · ${editing.invite_code}`
      : identity
  }

  return (
    <div className='flex flex-col gap-4 pt-3'>
      <form
        className='flex flex-wrap items-center gap-2'
        onSubmit={(event) => {
          event.preventDefault()
          setSearch(keyword.trim())
          setPage(1)
        }}
      >
        <Input
          className='w-64'
          value={keyword}
          onChange={(event) => setKeyword(event.target.value)}
          placeholder={t('Invite code or username')}
          aria-label={t('Search')}
        />
        <Button variant='brand' type='submit'>
          {t('Search')}
        </Button>
        {search !== '' && (
          <Button
            type='button'
            variant='outline'
            onClick={() => {
              setKeyword('')
              setSearch('')
              setPage(1)
            }}
          >
            {t('Reset')}
          </Button>
        )}
      </form>

      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isPending && !query.data ? (
        <LoadingState />
      ) : (
        <>
          <StaticDataTable
            tableClassName='min-w-[1100px]'
            tableProps={{ 'aria-label': t('Affiliates') }}
            data={query.data?.items ?? []}
            getRowKey={(row) => String(row.user_id)}
            emptyContent={
              <EmptyState className='min-h-32' title={t('No affiliates yet')} />
            }
            columns={[
              {
                id: 'user',
                header: t('Affiliate'),
                cellClassName: 'font-medium tabular-nums',
                cell: (row) => formatUserIdentity(row.user_id, row.username),
              },
              {
                id: 'invite_code',
                header: t('Invite code'),
                cell: (row) => (
                  <span className='font-mono text-xs'>
                    {row.invite_code || '-'}
                  </span>
                ),
              },
              {
                id: 'rate',
                header: t('Rate'),
                cell: (row) =>
                  row.rate_override === null || row.rate_override === undefined
                    ? t('Default')
                    : `${row.rate_override}%`,
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => (
                  <ReferralAffiliateStateBadges
                    status={row.status}
                    settlementEnabled={row.settlement_enabled !== false}
                    withdrawalEnabled={row.withdrawal_enabled !== false}
                    showNormalWhenClean
                  />
                ),
              },
              {
                id: 'invite_count',
                header: t('Referred users'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => formatNumber(row.invite_count ?? 0, locale),
              },
              {
                id: 'pending',
                header: t('Settling'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => formatUsd(Number(row.pending ?? 0), locale, 8),
              },
              {
                id: 'available',
                header: t('Withdrawable'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => formatUsd(Number(row.available ?? 0), locale, 8),
              },
              {
                id: 'withdrawn',
                header: t('Withdrawn'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => formatUsd(Number(row.withdrawn ?? 0), locale, 8),
              },
              {
                id: 'total_earned',
                header: t('Total earned'),
                className: 'text-right',
                cellClassName: 'text-right font-medium tabular-nums',
                cell: (row) =>
                  formatUsd(Number(row.total_earned ?? 0), locale, 8),
              },
              {
                id: 'risk',
                header: t('Risk'),
                cell: (row) => (
                  <span className='text-muted-foreground text-xs'>
                    {row.risk_note || row.risk_reason || '-'}
                  </span>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row) => (
                  <div className='flex justify-end gap-1'>
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      onClick={() => props.onViewCommissions(row)}
                    >
                      {t('View commissions')}
                    </Button>
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      disabled={closing}
                      onClick={() => openEditing(row)}
                    >
                      {t('Adjust')}
                    </Button>
                  </div>
                ),
              },
            ]}
          />
          <PageSwitcher
            page={page}
            total={query.data?.total ?? 0}
            pageSize={OWNER_PAGE_SIZE}
            onPageChange={setPage}
          />
        </>
      )}

      <Dialog
        open={editing !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !update.isPending && !verification.isActive) {
            closeEditing()
          }
        }}
        title={t('Adjust affiliate')}
        description={editingDescription}
      >
        {editing && (
          <div className='space-y-5'>
            <div className='space-y-2'>
              <Label htmlFor='site-adjust-reason'>{t('Reason')}</Label>
              <Input
                id='site-adjust-reason'
                value={reason}
                disabled={closing || update.isPending}
                onChange={(event) => setReason(event.target.value)}
              />
            </div>
            <div className='space-y-1.5'>
              <div className='flex items-end gap-2'>
                <div className='flex-1 space-y-2'>
                  <Label htmlFor='site-adjust-rate'>
                    {t('Own rate (%, max 30%), empty for site default')}
                  </Label>
                  <Input
                    id='site-adjust-rate'
                    type='number'
                    min={0}
                    max={MAX_SITE_REFERRAL_RATE_PERCENT}
                    step='0.01'
                    disabled={closing || update.isPending}
                    aria-invalid={rateInvalid}
                    value={rate}
                    onChange={(event) => setRate(event.target.value)}
                  />
                </div>
                <Button
                  type='button'
                  disabled={closing || update.isPending || rateInvalid}
                  onClick={() => act(editing, 'rate')}
                >
                  {t('Set rate')}
                </Button>
              </div>
              {rateInvalid && (
                <p role='alert' className='text-destructive text-xs'>
                  {t('Commission rate must be between 0% and 30%.')}
                </p>
              )}
            </div>
            <div className='space-y-2 border-t pt-4'>
              <p className='text-muted-foreground text-xs font-medium'>
                {t('Account controls')}
              </p>
              <div className='flex flex-wrap gap-2'>
                <Button
                  type='button'
                  size='sm'
                  variant={
                    editing.status === 'disabled' ? 'outline' : 'destructive'
                  }
                  disabled={closing || update.isPending}
                  onClick={() =>
                    act(
                      editing,
                      editing.status === 'disabled' ? 'restore' : 'disable'
                    )
                  }
                >
                  {editing.status === 'disabled'
                    ? t('Restore affiliate')
                    : t('Disable affiliate')}
                </Button>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={closing || update.isPending}
                  onClick={() =>
                    act(
                      editing,
                      editing.settlement_enabled === false
                        ? 'restore_settlement'
                        : 'freeze_settlement'
                    )
                  }
                >
                  {editing.settlement_enabled === false
                    ? t('Restore settlement')
                    : t('Freeze settlement')}
                </Button>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={closing || update.isPending}
                  onClick={() =>
                    act(
                      editing,
                      editing.withdrawal_enabled === false
                        ? 'restore_withdrawal'
                        : 'freeze_withdrawal'
                    )
                  }
                >
                  {editing.withdrawal_enabled === false
                    ? t('Restore withdrawals')
                    : t('Freeze withdrawals')}
                </Button>
              </div>
            </div>
          </div>
        )}
      </Dialog>

      <SiteManualBindingsCard siteId={props.siteId} closing={closing} />
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
