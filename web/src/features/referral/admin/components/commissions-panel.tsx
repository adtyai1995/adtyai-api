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
  COMMISSION_STATUS_VARIANTS,
  commissionSourceLabel,
  commissionStatusLabel,
} from '@/features/referral/lib/labels'
import {
  ReferralCommissionsShell,
  type CommissionRiskActionKind,
  type CommissionRiskPendingState,
} from '@/features/referral/shared/referral-commissions-shell'
import type { ReferralCommissionStatus } from '@/features/referral/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'

import {
  ADMIN_REFERRAL_PAGE_SIZE,
  adminReferralKeys,
  fetchAdminReferralCommissions,
  releaseAdminReferralCommission,
  voidAdminReferralCommission,
  type AdminReferralCommission,
} from '../api'

const COMMISSION_STATUSES: ReferralCommissionStatus[] = [
  'pending',
  'risk_held',
  'available',
  'frozen',
  'paid',
  'void',
  'clawed_back',
]

export type CommissionAffiliateFilter = {
  affiliateId?: number
  userId?: number
  username?: string
}

export function CommissionsPanel(props: {
  canAdjust?: boolean
  affiliateFilter: CommissionAffiliateFilter | null
  onClearAffiliateFilter: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n?.resolvedLanguage || i18n?.language)
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const canAdjust = Boolean(props.canAdjust)
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [pendingAction, setPendingAction] =
    useState<CommissionRiskPendingState | null>(null)

  const affiliateId = props.affiliateFilter?.affiliateId
  const affiliateUserId = props.affiliateFilter?.userId

  useEffect(() => {
    setPage(1)
  }, [affiliateId, affiliateUserId])

  const params = {
    p: page,
    page_size: ADMIN_REFERRAL_PAGE_SIZE,
    status: status || undefined,
    affiliate_id: affiliateId,
    affiliate_user_id: affiliateUserId,
    q: search || undefined,
  }

  const query = useAuthQuery({
    queryKey: adminReferralKeys.list('commissions', params),
    queryFn: () => fetchAdminReferralCommissions(params),
    placeholderData: keepPreviousData,
  })

  const riskActionMutation = useMutation({
    mutationFn: async (input: {
      id: number
      action: CommissionRiskActionKind
      reason: string
    }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.referral.admin.write',
        context: {
          action:
            input.action === 'release'
              ? 'commission.release'
              : 'commission.void',
          target_id: input.id,
        },
        title: t('Confirm it is you'),
        description:
          input.action === 'release'
            ? t(
                'Releasing a risk-held commission requires a fresh verification.'
              )
            : t(
                'Voiding a risk-held commission requires a fresh verification.'
              ),
      })
      if (!proof?.proof_token) return { cancelled: true as const }
      if (input.action === 'release') {
        await releaseAdminReferralCommission(
          input.id,
          input.reason,
          proof.proof_token
        )
      } else {
        await voidAdminReferralCommission(
          input.id,
          input.reason,
          proof.proof_token
        )
      }
      return { cancelled: false as const }
    },
    onSuccess: (outcome, variables) => {
      if (outcome.cancelled) return
      toast.success(
        variables.action === 'release'
          ? t('Risk-held commission released')
          : t('Risk-held commission voided')
      )
      setPendingAction(null)
      void queryClient.invalidateQueries({ queryKey: adminReferralKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (err) => handleServerError(err),
  })

  const rows = Array.isArray(query.data?.items) ? query.data.items : []

  const columns: StaticDataTableColumn<AdminReferralCommission>[] = [
    {
      id: 'time',
      header: t('Time'),
      cellClassName: 'tabular-nums whitespace-nowrap',
      cell: (row) =>
        row.created_at > 0 ? formatTimestamp(row.created_at) : '-',
    },
    {
      id: 'affiliate',
      header: t('Affiliate'),
      cellClassName: 'tabular-nums',
      cell: (row) =>
        formatUserIdentity(row.affiliate_user_id, row.affiliate_username),
    },
    {
      id: 'invitee',
      header: t('Invitee'),
      cellClassName: 'tabular-nums',
      cell: (row) =>
        formatUserIdentity(row.invitee_user_id, row.invitee_username),
    },
    {
      id: 'order',
      header: t('Order number'),
      cell: (row) => (
        <div className='flex flex-col gap-0.5'>
          <code className='font-mono text-xs break-all'>
            {row.source_trade_no || '-'}
          </code>
          {row.source_type && (
            <span className='text-muted-foreground text-xs'>
              {commissionSourceLabel(t, row.source_type)}
            </span>
          )}
        </div>
      ),
    },
    {
      id: 'base_amount',
      header: t('Base amount'),
      className: 'text-right',
      cellClassName: 'text-right tabular-nums',
      cell: (row) => formatUsd(Number(row.base_amount ?? 0), locale),
    },
    {
      id: 'rate',
      header: t('Rate'),
      className: 'text-right',
      cellClassName: 'text-right tabular-nums',
      cell: (row) => `${row.rate}%`,
    },
    {
      id: 'commission_amount',
      header: t('Commission'),
      className: 'text-right',
      cellClassName: 'text-right font-medium tabular-nums',
      cell: (row) => formatUsd(Number(row.commission_amount ?? 0), locale),
    },
    {
      id: 'status',
      header: t('Status'),
      cell: (row) => (
        <StatusBadge
          label={commissionStatusLabel(t, row.status)}
          variant={COMMISSION_STATUS_VARIANTS[row.status] ?? 'neutral'}
          copyable={false}
        />
      ),
    },
    {
      id: 'settle_at',
      header: t('Settles at'),
      cellClassName: 'tabular-nums whitespace-nowrap',
      cell: (row) => (row.settle_at > 0 ? formatTimestamp(row.settle_at) : '-'),
    },
    ...(canAdjust
      ? [
          {
            id: 'actions',
            header: t('Actions'),
            className: 'text-right',
            cellClassName: 'text-right whitespace-nowrap',
            cell: (row: AdminReferralCommission) =>
              row.status === 'risk_held' ? (
                <div className='flex justify-end gap-1'>
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={
                      riskActionMutation.isPending || verification.isActive
                    }
                    onClick={() =>
                      setPendingAction({
                        id: row.id,
                        amountUsd: Number(row.commission_amount ?? 0),
                        action: 'release',
                      })
                    }
                  >
                    {t('Release')}
                  </Button>
                  <Button
                    size='sm'
                    variant='destructive'
                    disabled={
                      riskActionMutation.isPending || verification.isActive
                    }
                    onClick={() =>
                      setPendingAction({
                        id: row.id,
                        amountUsd: Number(row.commission_amount ?? 0),
                        action: 'void',
                      })
                    }
                  >
                    {t('Void')}
                  </Button>
                </div>
              ) : null,
          },
        ]
      : []),
  ]

  return (
    <>
      <ReferralCommissionsShell
        searchPlaceholder={t('Search by trade no, affiliate or invitee')}
        allStatusesLabel={t('All statuses')}
        statusSelectClassName='w-44'
        statusOptions={COMMISSION_STATUSES.map((value) => ({
          value,
          label: commissionStatusLabel(t, value),
        }))}
        status={status}
        search={search}
        onStatusChange={setStatus}
        onSearchChange={setSearch}
        affiliateFilter={props.affiliateFilter}
        onClearAffiliateFilter={props.onClearAffiliateFilter}
        rows={rows}
        columns={columns}
        total={Number(query.data?.total) || 0}
        page={page}
        pageSize={ADMIN_REFERRAL_PAGE_SIZE}
        onPageChange={setPage}
        isPending={query.isPending && !query.data}
        isError={query.isError}
        onRetry={() => void query.refetch()}
        locale={locale}
        riskReasonInputId='admin-commission-risk-reason'
        pendingRiskAction={verification.isActive ? null : pendingAction}
        riskActionPending={
          riskActionMutation.isPending || verification.isActive
        }
        onCloseRiskAction={() => {
          if (!riskActionMutation.isPending && !verification.isActive) {
            setPendingAction(null)
          }
        }}
        onConfirmRiskAction={(input) => riskActionMutation.mutate(input)}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
