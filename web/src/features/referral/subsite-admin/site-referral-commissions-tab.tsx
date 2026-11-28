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
import { keepPreviousData, useMutation, useQueryClient } from '@tanstack/react-query'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { PageSwitcher } from '@/components/data-table'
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
  type SiteRiskCommissionAction,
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
  const closing = Boolean(props.closing)
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [keyword, setKeyword] = useState('')
  const [search, setSearch] = useState('')
  const [pendingAction, setPendingAction] = useState<{
    row: SiteReferralCommissionItem
    action: SiteRiskCommissionAction
  } | null>(null)
  const [actionReason, setActionReason] = useState('')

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

  const riskActionMutation = useMutation({
    mutationFn: (input: {
      id: number
      action: SiteRiskCommissionAction
      reason: string
    }) => postOwnerSiteCommissionRiskAction(input.id, input.action, input.reason),
    onSuccess: (_data, variables) => {
      toast.success(
        variables.action === 'release'
          ? t('Risk-held commission released')
          : t('Risk-held commission voided')
      )
      setPendingAction(null)
      setActionReason('')
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => handleServerError(error),
  })

  const openRiskAction = (
    row: SiteReferralCommissionItem,
    action: SiteRiskCommissionAction
  ) => {
    setPendingAction({ row, action })
    setActionReason('')
  }

  const closeRiskAction = () => {
    if (riskActionMutation.isPending) return
    setPendingAction(null)
    setActionReason('')
  }

  let pendingActionDesc = ''
  if (pendingAction) {
    const amount = formatUsd(
      Number(pendingAction.row.amount_usd ?? 0),
      locale
    )
    pendingActionDesc =
      pendingAction.action === 'release'
        ? t(
            'Release this risk-held commission ({{amount}}) into withdrawable balance?',
            { amount }
          )
        : t(
            'Permanently void this risk-held commission ({{amount}})? This cannot be undone.',
            { amount }
          )
  }

  return (
    <div className='flex flex-col gap-3 pt-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <form
          className='flex flex-wrap items-center gap-2'
          onSubmit={(event) => {
            event.preventDefault()
            setSearch(keyword.trim())
            setPage(1)
          }}
        >
          <Input
            className='w-72'
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
            placeholder={t('Search by trade no, username or ID')}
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
        <NativeSelect
          aria-label={t('Status')}
          value={status}
          onChange={(event) => {
            setStatus(event.target.value)
            setPage(1)
          }}
        >
          <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
          {COMMISSION_STATUS_OPTIONS.map((value) => (
            <NativeSelectOption key={value} value={value}>
              {siteCommissionStatusLabel(t, value)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>

      {props.affiliateFilter && (
        <div className='flex flex-wrap items-center gap-2'>
          <Badge variant='secondary' className='gap-1.5 py-1 pr-1.5 pl-2.5'>
            <span className='tabular-nums'>
              {t('Affiliate')}:{' '}
              {formatUserIdentity(
                props.affiliateFilter.userId,
                props.affiliateFilter.username
              )}
            </span>
            <button
              type='button'
              className='hover:bg-muted-foreground/20 inline-flex size-4 items-center justify-center rounded-sm transition-colors'
              aria-label={t('Clear filter')}
              onClick={() => {
                props.onClearAffiliateFilter()
                setPage(1)
              }}
            >
              <X className='size-3' aria-hidden='true' />
            </button>
          </Badge>
        </div>
      )}

      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isPending && !query.data ? (
        <LoadingState />
      ) : (
        <>
          <StaticDataTable
            tableClassName='min-w-[1060px]'
            tableProps={{ 'aria-label': t('Commission details') }}
            data={query.data?.items ?? []}
            getRowKey={(row) => String(row.id)}
            emptyContent={
              <EmptyState className='min-h-32' title={t('No commission yet')} />
            }
            columns={[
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
                cell: (row) =>
                  formatUserIdentity(row.inviter_id, row.inviter_username),
              },
              {
                id: 'invitee',
                header: t('Invitee'),
                cellClassName: 'tabular-nums',
                cell: (row) =>
                  formatUserIdentity(row.invitee_id, row.invitee_username),
              },
              {
                id: 'order_amount',
                header: t('Base amount'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) =>
                  formatUsd(Number(row.order_amount_usd ?? 0), locale),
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
                cell: (row) => formatUsd(Number(row.amount_usd ?? 0), locale),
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
                      <span>
                        {formatUsd(Number(row.covered_usd ?? 0), locale)}
                      </span>
                      {remaining > 0 && (
                        <span className='text-muted-foreground text-xs'>
                          {t('Remaining')}: {formatUsd(remaining, locale)}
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
                cell: (row) => (
                  <div className='flex flex-col text-xs tabular-nums'>
                    <span>
                      {row.created_at > 0
                        ? formatTimestamp(row.created_at)
                        : '-'}
                    </span>
                    {row.settle_at > 0 && (
                      <span className='text-muted-foreground'>
                        {t('Settles at')}: {formatTimestamp(row.settle_at)}
                      </span>
                    )}
                  </div>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right whitespace-nowrap',
                cell: (row) =>
                  row.status === 'risk_held' ||
                  row.coverage_status === 'risk_held' ? (
                    <div className='flex justify-end gap-1'>
                      <Button
                        type='button'
                        size='sm'
                        variant='outline'
                        disabled={closing || riskActionMutation.isPending}
                        onClick={() => openRiskAction(row, 'release')}
                      >
                        {t('Release')}
                      </Button>
                      <Button
                        type='button'
                        size='sm'
                        variant='destructive'
                        disabled={closing || riskActionMutation.isPending}
                        onClick={() => openRiskAction(row, 'void')}
                      >
                        {t('Void')}
                      </Button>
                    </div>
                  ) : null,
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

      <ConfirmDialog
        open={pendingAction !== null}
        onOpenChange={(open) => {
          if (!open) closeRiskAction()
        }}
        title={
          pendingAction?.action === 'release'
            ? t('Release commission')
            : t('Void commission')
        }
        desc={pendingActionDesc}
        destructive={pendingAction?.action === 'void'}
        confirmText={
          pendingAction?.action === 'release' ? t('Release') : t('Void')
        }
        isLoading={riskActionMutation.isPending}
        handleConfirm={() => {
          if (!pendingAction) return
          riskActionMutation.mutate({
            id: pendingAction.row.id,
            action: pendingAction.action,
            reason: actionReason,
          })
        }}
      >
        <div className='space-y-2 py-2'>
          <Label htmlFor='site-commission-risk-reason'>
            {t('Reason (optional)')}
          </Label>
          <Input
            id='site-commission-risk-reason'
            value={actionReason}
            disabled={riskActionMutation.isPending}
            onChange={(event) => setActionReason(event.target.value)}
          />
        </div>
      </ConfirmDialog>
    </div>
  )
}
