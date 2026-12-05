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
import { Input } from '@/components/ui/input'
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
import { decimalRateToPercentString } from '@/lib/rate-format'
import { parsePositiveIntId } from '@/lib/url-validation'

import {
  ADMIN_REFERRAL_PAGE_SIZE,
  adminReferralKeys,
  fetchAdminReferralCommissions,
  releaseAdminReferralCommission,
  voidAdminReferralCommission,
  type AdminReferralCommission,
  type AdminReferralCommissionProgramKind,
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

const CLOSED_SITE_COMMISSION_STATUSES: ReferralCommissionStatus[] = [
  'risk_held',
  'pending_coverage',
  'covered',
  'available',
  'frozen',
  'paid',
  'void',
  'clawed_back',
]

function canReleaseCommission(
  programKind: AdminReferralCommissionProgramKind,
  row: AdminReferralCommission
): boolean {
  if (programKind === 'site_invite_closed') {
    return (
      row.status === 'risk_held' ||
      row.status === 'pending_coverage' ||
      row.status === 'covered'
    )
  }
  if (row.status === 'risk_held') {
    return true
  }
  if (row.status === 'pending') {
    const nowSec = Math.floor(Date.now() / 1000)
    return (row.settle_at ?? 0) <= nowSec
  }
  return false
}

function canVoidCommission(
  programKind: AdminReferralCommissionProgramKind,
  status: string
): boolean {
  if (programKind === 'site_invite_closed') {
    return (
      status === 'risk_held' ||
      status === 'pending_coverage' ||
      status === 'covered'
    )
  }
  return status === 'risk_held'
}

function formatCommissionRate(
  rate: number,
  programKind: AdminReferralCommissionProgramKind
): string {
  if (
    programKind === 'site_invite_closed' &&
    Number.isFinite(rate) &&
    rate <= 1
  ) {
    const pct = decimalRateToPercentString(String(rate))
    return pct ? `${pct}%` : `${rate}%`
  }
  return `${rate}%`
}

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
  const [programKind, setProgramKind] =
    useState<AdminReferralCommissionProgramKind>('main_referral')
  const [siteIdInput, setSiteIdInput] = useState('')
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [search, setSearch] = useState('')
  const [pendingAction, setPendingAction] =
    useState<CommissionRiskPendingState | null>(null)

  const affiliateId = props.affiliateFilter?.affiliateId
  const affiliateUserId = props.affiliateFilter?.userId
  const isClosedSiteMode = programKind === 'site_invite_closed'
  const commissionDigits = isClosedSiteMode ? 8 : 6

  useEffect(() => {
    if (affiliateId || affiliateUserId) {
      setProgramKind('main_referral')
      setSiteIdInput('')
      setStatus('')
    }
    setPage(1)
  }, [affiliateId, affiliateUserId])

  const trimmedSiteId = siteIdInput.trim()
  const parsedSiteId = parsePositiveIntId(trimmedSiteId)
  const siteIdInvalid =
    isClosedSiteMode && trimmedSiteId !== '' && parsedSiteId === null

  const params = {
    p: page,
    page_size: ADMIN_REFERRAL_PAGE_SIZE,
    program_kind: programKind,
    site_id: isClosedSiteMode ? (parsedSiteId ?? undefined) : undefined,
    status: status || undefined,
    affiliate_id: isClosedSiteMode ? undefined : affiliateId,
    affiliate_user_id: isClosedSiteMode ? undefined : affiliateUserId,
    q: search || undefined,
  }

  const query = useAuthQuery({
    queryKey: adminReferralKeys.list('commissions', params),
    queryFn: () => fetchAdminReferralCommissions(params),
    enabled: !siteIdInvalid,
    placeholderData: keepPreviousData,
  })

  const riskActionMutation = useMutation({
    mutationFn: async (input: {
      id: number
      action: CommissionRiskActionKind
      reason: string
    }) => {
      let description: string
      if (isClosedSiteMode) {
        description =
          input.action === 'release'
            ? t(
                'Releasing a closed-site invite commission requires a fresh verification.'
              )
            : t(
                'Voiding a closed-site invite commission requires a fresh verification.'
              )
      } else {
        description =
          input.action === 'release'
            ? t(
                'Releasing a risk-held commission requires a fresh verification.'
              )
            : t('Voiding a risk-held commission requires a fresh verification.')
      }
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
        description,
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
      let successMessage: string
      if (isClosedSiteMode) {
        successMessage =
          variables.action === 'release'
            ? t('Closed-site invite commission released')
            : t('Closed-site invite commission voided')
      } else {
        successMessage =
          variables.action === 'release'
            ? t('Risk-held commission released')
            : t('Risk-held commission voided')
      }
      toast.success(successMessage)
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
              {row.site_id && row.site_id > 0 ? ` · #${row.site_id}` : ''}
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
      cell: (row) => formatCommissionRate(row.rate, programKind),
    },
    {
      id: 'commission_amount',
      header: t('Commission'),
      className: 'text-right',
      cellClassName: 'text-right font-medium tabular-nums',
      cell: (row) =>
        formatUsd(Number(row.commission_amount ?? 0), locale, commissionDigits),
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
      cell: (row) => {
        const ts = row.settle_at > 0 ? row.settle_at : (row.available_at ?? 0)
        return ts > 0 ? formatTimestamp(ts) : '-'
      },
    },
    ...(canAdjust
      ? [
          {
            id: 'actions',
            header: t('Actions'),
            className: 'text-right',
            cellClassName: 'text-right whitespace-nowrap',
            cell: (row: AdminReferralCommission) => {
              const showRelease = canReleaseCommission(programKind, row)
              const showVoid = canVoidCommission(programKind, row.status)
              if (!showRelease && !showVoid) {
                return null
              }
              return (
                <div className='flex justify-end gap-1'>
                  {showRelease && (
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={
                        riskActionMutation.isPending || verification.isActive
                      }
                      onClick={() => {
                        const amount = formatUsd(
                          Number(row.commission_amount ?? 0),
                          locale,
                          commissionDigits
                        )
                        setPendingAction({
                          id: row.id,
                          amountUsd: Number(row.commission_amount ?? 0),
                          action: 'release',
                          description: isClosedSiteMode
                            ? t(
                                'Release this closed-site invite commission ({{amount}}) into withdrawable balance?',
                                { amount }
                              )
                            : t(
                                'Release this risk-held commission ({{amount}}) into withdrawable balance?',
                                { amount }
                              ),
                        })
                      }}
                    >
                      {t('Release')}
                    </Button>
                  )}
                  {showVoid && (
                    <Button
                      size='sm'
                      variant='destructive'
                      disabled={
                        riskActionMutation.isPending || verification.isActive
                      }
                      onClick={() => {
                        const amount = formatUsd(
                          Number(row.commission_amount ?? 0),
                          locale,
                          commissionDigits
                        )
                        setPendingAction({
                          id: row.id,
                          amountUsd: Number(row.commission_amount ?? 0),
                          action: 'void',
                          description: isClosedSiteMode
                            ? t(
                                'Permanently void or write off this closed-site invite commission ({{amount}})? This cannot be undone.',
                                { amount }
                              )
                            : t(
                                'Permanently void this risk-held commission ({{amount}})? This cannot be undone.',
                                { amount }
                              ),
                        })
                      }}
                    >
                      {t('Void')}
                    </Button>
                  )}
                </div>
              )
            },
          },
        ]
      : []),
  ]

  const statusList = isClosedSiteMode
    ? CLOSED_SITE_COMMISSION_STATUSES
    : COMMISSION_STATUSES

  const headerContent = (
    <div className='flex flex-wrap items-center justify-between gap-2'>
      <div
        role='group'
        aria-label={t('Commission view')}
        className='flex flex-wrap items-center gap-2'
      >
        <Button
          type='button'
          size='sm'
          variant={programKind === 'main_referral' ? 'brand' : 'outline'}
          aria-pressed={programKind === 'main_referral'}
          onClick={() => {
            if (programKind === 'main_referral') return
            setProgramKind('main_referral')
            setSiteIdInput('')
            setStatus('')
            setPage(1)
          }}
        >
          {t('Main referral')}
        </Button>
        <Button
          type='button'
          size='sm'
          variant={programKind === 'site_invite_closed' ? 'brand' : 'outline'}
          aria-pressed={programKind === 'site_invite_closed'}
          onClick={() => {
            if (programKind === 'site_invite_closed') return
            setProgramKind('site_invite_closed')
            setStatus('')
            setPage(1)
            if (props.affiliateFilter) {
              props.onClearAffiliateFilter()
            }
          }}
        >
          {t('Closed-site invite commissions')}
        </Button>
      </div>
      {isClosedSiteMode && (
        <div className='flex flex-wrap items-center gap-2'>
          <Input
            className='w-40 tabular-nums'
            inputMode='numeric'
            value={siteIdInput}
            aria-label={t('Filter by site ID')}
            aria-invalid={siteIdInvalid}
            placeholder={t('Site ID')}
            onChange={(event) => {
              setSiteIdInput(event.target.value)
              setPage(1)
            }}
          />
          {siteIdInvalid && (
            <span className='text-destructive text-xs' role='alert'>
              {t('Enter a positive site ID')}
            </span>
          )}
        </div>
      )}
    </div>
  )

  return (
    <>
      <ReferralCommissionsShell
        headerContent={headerContent}
        searchPlaceholder={t('Search by trade no, affiliate or invitee')}
        allStatusesLabel={t('All statuses')}
        statusSelectClassName='w-44'
        statusOptions={statusList.map((value) => ({
          value,
          label: commissionStatusLabel(t, value),
        }))}
        status={status}
        search={search}
        onStatusChange={setStatus}
        onSearchChange={setSearch}
        affiliateFilter={isClosedSiteMode ? null : props.affiliateFilter}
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
