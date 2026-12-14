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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'

import {
  getFlaggedCustomers,
  getSiteReports,
  handleSiteReport,
  reviewFlaggedCustomer,
  SITE_ADMIN_PAGE_SIZE,
  siteAdminKeys,
} from '../api'

/** Flagged customers and owner reports. Resolving a report calls the review API. */
export function ReviewsPanel() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [flaggedPage, setFlaggedPage] = useState(1)
  const [reportsPage, setReportsPage] = useState(1)
  const [confirmReview, setConfirmReview] = useState<{
    userId: number
    userLabel: string
  } | null>(null)
  const [confirmResolve, setConfirmResolve] = useState<{
    id: number
    userLabel: string
  } | null>(null)
  const flagged = useAuthQuery({
    queryKey: siteAdminKeys.list('flagged', { p: flaggedPage }),
    queryFn: () => getFlaggedCustomers(flaggedPage),
  })
  const reports = useAuthQuery({
    queryKey: siteAdminKeys.list('reports', { p: reportsPage }),
    queryFn: () => getSiteReports(reportsPage),
  })
  useEffect(() => {
    if (!flagged.data) return
    const maxPage = Math.max(
      1,
      Math.ceil((flagged.data.total ?? 0) / SITE_ADMIN_PAGE_SIZE)
    )
    if (flaggedPage > maxPage) {
      setFlaggedPage(maxPage)
    }
  }, [flagged.data, flaggedPage])
  useEffect(() => {
    if (!reports.data) return
    const maxPage = Math.max(
      1,
      Math.ceil((reports.data.total ?? 0) / SITE_ADMIN_PAGE_SIZE)
    )
    if (reportsPage > maxPage) {
      setReportsPage(maxPage)
    }
  }, [reports.data, reportsPage])
  const review = useMutation({
    mutationFn: (userId: number) => reviewFlaggedCustomer(userId, true),
    onSuccess: () => {
      toast.success(t('Customer marked as reviewed'))
      setConfirmReview(null)
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (error) => handleServerError(error),
  })
  const resolve = useMutation({
    mutationFn: (id: number) =>
      handleSiteReport(id, { status: 'resolved', note: '' }),
    onSuccess: () => {
      toast.success(t('Report resolved'))
      setConfirmResolve(null)
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (error) => handleServerError(error),
  })
  const flaggedRows = Array.isArray(flagged.data?.items)
    ? flagged.data.items
    : []
  const reportRows = Array.isArray(reports.data?.items)
    ? reports.data.items
    : []
  const retry = () => {
    void flagged.refetch()
    void reports.refetch()
  }
  if (
    (flagged.isError && !flagged.data) ||
    (reports.isError && !reports.data)
  ) {
    return <ErrorState onRetry={retry} />
  }

  const riskLabel = (flag: string) => {
    if (flag === 'self_use') return t('Possible self-use')
    if (flag === 'migration') return t('Possible main site migration')
    if (flag === 'partner_overlap') return t('Partner overlap')
    return flag
  }

  return (
    <div className='flex flex-col gap-8'>
      {(flagged.isError || reports.isError) && <ErrorState onRetry={retry} />}
      <ContentSection title={t('Risk')}>
        <StaticDataTable
          tableProps={{ 'aria-label': t('Risk') }}
          data={flaggedRows}
          getRowKey={(row) => `${row.site_id}-${row.user_id}`}
          emptyContent={
            <EmptyState className='min-h-24' title={t('No data')} />
          }
          columns={[
            {
              id: 'user',
              header: t('User'),
              cellClassName: 'tabular-nums font-medium',
              cell: (row) => formatUserIdentity(row.user_id, row.username),
            },
            {
              id: 'reason',
              header: t('Reason'),
              cell: (row) => (
                <span className='text-dim text-[13px]'>
                  {row.risk_reason || riskLabel(row.risk_flag)}
                </span>
              ),
            },
            {
              id: 'actions',
              header: t('Actions'),
              className: 'text-right',
              cellClassName: 'text-right',
              cell: (row) => (
                <Button
                  size='sm'
                  variant='brand'
                  onClick={() =>
                    setConfirmReview({
                      userId: row.user_id,
                      userLabel: formatUserIdentity(row.user_id, row.username),
                    })
                  }
                  disabled={row.reviewed || review.isPending}
                >
                  {t('Review this customer')}
                </Button>
              ),
            },
          ]}
        />
        <PageSwitcher
          page={flaggedPage}
          total={flagged.data?.total ?? 0}
          pageSize={SITE_ADMIN_PAGE_SIZE}
          onPageChange={setFlaggedPage}
        />
      </ContentSection>
      <ContentSection title={t('Reports')}>
        <StaticDataTable
          tableProps={{ 'aria-label': t('Reports') }}
          data={reportRows}
          getRowKey={(row) => String(row.id)}
          emptyContent={
            <EmptyState className='min-h-24' title={t('No data')} />
          }
          columns={[
            {
              id: 'user',
              header: t('User'),
              cellClassName: 'tabular-nums font-medium',
              cell: (row) => formatUserIdentity(row.user_id, row.username),
            },
            {
              id: 'reason',
              header: t('Reason'),
              cell: (row) => (
                <span className='text-dim text-[13px]'>{row.reason}</span>
              ),
            },
            {
              id: 'actions',
              header: t('Actions'),
              className: 'text-right',
              cellClassName: 'text-right',
              cell: (row) => (
                <Button
                  size='sm'
                  variant='brand'
                  onClick={() =>
                    setConfirmResolve({
                      id: row.id,
                      userLabel: formatUserIdentity(row.user_id, row.username),
                    })
                  }
                  disabled={resolve.isPending}
                >
                  {t('Resolve report')}
                </Button>
              ),
            },
          ]}
        />
        <PageSwitcher
          page={reportsPage}
          total={reports.data?.total ?? 0}
          pageSize={SITE_ADMIN_PAGE_SIZE}
          onPageChange={setReportsPage}
        />
      </ContentSection>
      <ConfirmDialog
        open={confirmReview !== null}
        onOpenChange={(open) => {
          if (!open && !review.isPending) setConfirmReview(null)
        }}
        title={t('Review this customer')}
        desc={t(
          'Confirm marking {{user}} as reviewed. This will release previously withheld earnings from this customer for normal settlement. Future earnings will also be settled normally.',
          { user: confirmReview?.userLabel ?? '' }
        )}
        confirmText={t('Confirm')}
        isLoading={review.isPending}
        handleConfirm={() => {
          if (confirmReview) review.mutate(confirmReview.userId)
        }}
      />
      <ConfirmDialog
        open={confirmResolve !== null}
        onOpenChange={(open) => {
          if (!open && !resolve.isPending) setConfirmResolve(null)
        }}
        title={t('Resolve report')}
        desc={t('Confirm marking the report for {{user}} as resolved.', {
          user: confirmResolve?.userLabel ?? '',
        })}
        confirmText={t('Confirm')}
        isLoading={resolve.isPending}
        handleConfirm={() => {
          if (confirmResolve) resolve.mutate(confirmResolve.id)
        }}
      />
    </div>
  )
}
