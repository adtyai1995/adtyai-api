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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import type { StaticDataTableColumn } from '@/components/data-table/static/static-data-table'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  ReferralCommissionsShell,
  type CommissionRiskActionKind,
  type CommissionRiskPendingState,
} from '@/features/referral/shared/referral-commissions-shell'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import { OWNER_PAGE_SIZE, siteOwnerKeys } from '@/lib/adty-query-keys'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'

import {
  getOwnerSiteReferralCommissions,
  type SiteReferralCommissionItem,
} from './api'
import {
  COMMISSION_STATUS_OPTIONS,
  coverageStatusLabel,
  formatSiteRate,
  postOwnerSiteCommissionRiskAction,
  siteCommissionStatusLabel,
  siteCommissionStatusVariant,
  type SubsiteAffiliateFilter,
} from './site-referral-helpers'

export function SiteCommissionsTab(props: {
  closing?: boolean
  affiliateFilter: SubsiteAffiliateFilter | null
  onClearAffiliateFilter: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n?.resolvedLanguage || i18n?.language)
  const queryClient = useQueryClient()
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [pendingAction, setPendingAction] =
    useState<CommissionRiskPendingState | null>(null)

  const inviterUserId = props.affiliateFilter?.userId

  useEffect(() => {
    setPage(1)
  }, [inviterUserId])

  const query = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral-commissions', {
      page,
      status,
      search,
      inviterUserId,
    }),
    queryFn: () =>
      getOwnerSiteReferralCommissions(
        page,
        OWNER_PAGE_SIZE,
        status,
        search,
        inviterUserId
      ),
    placeholderData: keepPreviousData,
  })

  const verification = useSecureVerification()

  const riskActionMutation = useMutation({
    mutationFn: async (input: {
      id: number
      action: CommissionRiskActionKind
      reason: string
    }) => {
      const proof = await verification.requestVerification({
        scope: 'site.owner.manage',
        context: {
          action:
            input.action === 'release'
              ? 'commission.release'
              : 'commission.void',
          target: input.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Updating a risk-held commission requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await postOwnerSiteCommissionRiskAction(
        input.id,
        input.action,
        input.reason,
        proof.proof_token
      )
      return true
    },
    onSuccess: (submitted, variables) => {
      if (!submitted) return
      toast.success(
        variables.action === 'release'
          ? t('Risk-held commission released')
          : t('Risk-held commission voided')
      )
      setPendingAction(null)
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => handleServerError(error),
  })

  const columns: StaticDataTableColumn<SiteReferralCommissionItem>[] = [
    {
      id: 'trade_no',
      header: t('Order number'),
      cell: (row) => (
        <code className='font-mono text-xs break-all'>
          {row.trade_no || `#${row.order_id}`}
        </code>
      ),
    },
    {
      id: 'inviter',
      header: t('Inviter'),
      cellClassName: 'tabular-nums',
      cell: (row) => formatUserIdentity(row.inviter_id, row.inviter_username),
    },
    {
      id: 'invitee',
      header: t('Invitee'),
      cellClassName: 'tabular-nums',
      cell: (row) => formatUserIdentity(row.invitee_id, row.invitee_username),
    },
    {
      id: 'order_amount',
      header: t('Base amount'),
      className: 'text-right',
      cellClassName: 'text-right tabular-nums',
      cell: (row) => formatUsd(Number(row.order_amount_usd ?? 0), locale),
    },
    {
      id: 'rate',
      header: t('Rate'),
      className: 'text-right',
      cellClassName: 'text-right tabular-nums',
      cell: (row) => formatSiteRate(row.rate),
    },
    {
      id: 'amount',
      header: t('Commission'),
      className: 'text-right',
      cellClassName: 'text-right font-medium tabular-nums',
      cell: (row) => formatUsd(Number(row.amount_usd ?? 0), locale, 8),
    },
    {
      id: 'covered',
      header: t('Covered amount'),
      className: 'text-right',
      cellClassName: 'text-right tabular-nums',
      cell: (row) => {
        const remaining = Number(row.remaining_usd ?? 0)
        return (
          <div className='flex flex-col items-end'>
            <span>{formatUsd(Number(row.covered_usd ?? 0), locale, 8)}</span>
            {remaining > 0 && (
              <span className='text-muted-foreground text-xs'>
                {t('Remaining')}: {formatUsd(remaining, locale, 8)}
              </span>
            )}
          </div>
        )
      },
    },
    {
      id: 'status',
      header: t('Status'),
      cell: (row) => {
        const showCoverageHint =
          row.coverage_status !== '' &&
          row.coverage_status !== row.status &&
          row.coverage_status !== 'covered' &&
          row.coverage_status !== 'full'
        return (
          <div className='flex flex-col items-start gap-1'>
            <StatusBadge
              label={siteCommissionStatusLabel(t, row.status)}
              variant={siteCommissionStatusVariant(row.status)}
              copyable={false}
            />
            {showCoverageHint && (
              <span className='text-muted-foreground text-xs'>
                {coverageStatusLabel(t, row.coverage_status)}
              </span>
            )}
          </div>
        )
      },
    },
    {
      id: 'time',
      header: t('Created / Settle time'),
      cell: (row) => {
        const releaseAt =
          row.available_at && row.available_at > 0
            ? row.available_at
            : row.settle_at
        let releaseLabel = t('Settles at')
        if (row.status === 'covered') {
          releaseLabel = t('Expected release')
        } else if (row.status === 'available') {
          releaseLabel = t('Settled at')
        }
        return (
          <div className='flex flex-col text-xs tabular-nums'>
            <span>
              {row.created_at > 0 ? formatTimestamp(row.created_at) : '-'}
            </span>
            {releaseAt > 0 && (
              <span className='text-muted-foreground'>
                {releaseLabel}: {formatTimestamp(releaseAt)}
              </span>
            )}
          </div>
        )
      },
    },
    {
      id: 'actions',
      header: t('Actions'),
      className: 'text-right',
      cellClassName: 'text-right whitespace-nowrap',
      cell: (row) =>
        row.status === 'risk_held' || row.coverage_status === 'risk_held' ? (
          <div className='flex justify-end gap-1'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={riskActionMutation.isPending}
              onClick={() =>
                setPendingAction({
                  id: row.id,
                  amountUsd: Number(row.amount_usd ?? 0),
                  action: 'release',
                  description: t(
                    'Release this risk-held commission ({{amount}}) into withdrawable balance?',
                    {
                      amount: formatUsd(Number(row.amount_usd ?? 0), locale, 8),
                    }
                  ),
                })
              }
            >
              {t('Release')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant='destructive'
              disabled={riskActionMutation.isPending}
              onClick={() =>
                setPendingAction({
                  id: row.id,
                  amountUsd: Number(row.amount_usd ?? 0),
                  action: 'void',
                  description: t(
                    'Permanently void this risk-held commission ({{amount}})? This cannot be undone.',
                    {
                      amount: formatUsd(Number(row.amount_usd ?? 0), locale, 8),
                    }
                  ),
                })
              }
            >
              {t('Void')}
            </Button>
          </div>
        ) : null,
    },
  ]

  return (
    <>
      <ReferralCommissionsShell
        className='flex flex-col gap-3 pt-3'
        tableClassName='min-w-[1060px]'
        searchPlaceholder={t('Search by trade no, username or ID')}
        allStatusesLabel={t('All')}
        statusOptions={COMMISSION_STATUS_OPTIONS.map((value) => ({
          value,
          label: siteCommissionStatusLabel(t, value),
        }))}
        status={status}
        search={search}
        onStatusChange={setStatus}
        onSearchChange={setSearch}
        affiliateFilter={props.affiliateFilter}
        onClearAffiliateFilter={props.onClearAffiliateFilter}
        rows={query.data?.items ?? []}
        columns={columns}
        total={query.data?.total ?? 0}
        page={page}
        pageSize={OWNER_PAGE_SIZE}
        onPageChange={setPage}
        isPending={query.isPending && !query.data}
        isError={query.isError}
        onRetry={() => void query.refetch()}
        locale={locale}
        riskReasonInputId='site-commission-risk-reason'
        pendingRiskAction={verification.isActive ? null : pendingAction}
        riskActionPending={riskActionMutation.isPending}
        onCloseRiskAction={() => {
          if (!verification.isActive && !riskActionMutation.isPending) {
            setPendingAction(null)
          }
        }}
        onConfirmRiskAction={(input) => riskActionMutation.mutate(input)}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
