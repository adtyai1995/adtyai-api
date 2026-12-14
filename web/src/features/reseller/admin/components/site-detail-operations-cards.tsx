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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { financialDisplayText } from '@/lib/finance-display'
import { formatTimestampToDate } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'

import {
  getCloseMail,
  resolveCloseMail,
  siteAdminKeys,
  type CloseMailRecipient,
} from '../api'
import type { SiteAudit } from '../types'
import {
  closeMailBatchStatusLabel,
  closeMailRecipientStatusLabel,
  siteAuditActionLabel,
} from './site-detail-labels'

const ACTIVE_CLOSE_MAIL_STATUSES = new Set([
  'active',
  'pending',
  'queued',
  'sending',
  'running',
  'retryable',
  'retry',
  'retrying',
])

export function CloseMailCard(props: { siteId: number }) {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const [page, setPage] = useState(1)
  const [batch, setBatch] = useState(0)
  const [reason, setReason] = useState('')
  const query = useAuthQuery({
    queryKey: siteAdminKeys.list('close-mail', {
      siteId: props.siteId,
      batch,
      page,
    }),
    queryFn: () => getCloseMail(props.siteId, batch, page),
    refetchInterval: (q) => {
      if (q.state.status === 'error') return false
      const payload = q.state.data
      if (!payload) return 30_000
      const currentBatch = payload.batches.find(
        (b) => b.id === payload.batch_id
      )
      const batchActive =
        currentBatch !== undefined &&
        ACTIVE_CLOSE_MAIL_STATUSES.has(currentBatch.retry_status)
      const recipientActive = payload.recipients.some((r) =>
        ACTIVE_CLOSE_MAIL_STATUSES.has(r.status)
      )
      return batchActive || recipientActive ? 30_000 : false
    },
  })
  const resolve = useMutation({
    mutationFn: async ({
      row,
      decision,
    }: {
      row: CloseMailRecipient
      decision: string
    }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.lifecycle',
        context: { site_id: props.siteId, action: 'close_mail_resolve' },
        title: t('Confirm it is you'),
        description: t(
          'Resolving a closure notification record requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await resolveCloseMail(
        props.siteId,
        row,
        decision,
        reason,
        proof.proof_token
      )
      return true
    },
    onSuccess: (resolved) => {
      if (!resolved) return
      setReason('')
      void query.refetch()
    },
    onError: (error) => handleServerError(error),
  })

  if (query.isError) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }
  const data = query.data
  return (
    <ContentSection title={t('Closure notification delivery')}>
      {query.isPending && <LoadingState />}
      {data && (
        <>
          <div className='flex flex-wrap items-end gap-3'>
            <div className='flex flex-col gap-1'>
              <Label htmlFor={`close-mail-batch-${props.siteId}`}>
                {t('Notification batch')}
              </Label>
              <NativeSelect
                id={`close-mail-batch-${props.siteId}`}
                value={String(data.batch_id)}
                onChange={(event) => {
                  setBatch(Number(event.target.value))
                  setPage(1)
                }}
              >
                {data.batches.map((b) => (
                  <NativeSelectOption key={b.id} value={String(b.id)}>
                    #{b.id} ·{' '}
                    {b.execute_at > 0
                      ? formatTimestampToDate(b.execute_at)
                      : t('Unknown')}{' '}
                    · {closeMailBatchStatusLabel(b.retry_status, t)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            <div className='max-w-md min-w-56 flex-1 space-y-1'>
              <Label htmlFor={`close-mail-reason-${props.siteId}`}>
                {t('Reconciliation note')}
              </Label>
              <Input
                id={`close-mail-reason-${props.siteId}`}
                value={reason}
                onChange={(event) => setReason(event.target.value)}
              />
            </div>
          </div>
          {data.recipients.length === 0 ? (
            <EmptyState className='min-h-16' title={t('No data')} bordered />
          ) : (
            <div className='border-border divide-border bg-card divide-y overflow-hidden rounded-[14px] border'>
              {data.recipients.map((row) => (
                <div
                  key={row.id}
                  className='flex flex-wrap items-center justify-between gap-2 px-5 py-3 text-sm'
                >
                  <div>
                    <span>
                      {row.email} ·{' '}
                      {closeMailRecipientStatusLabel(row.status, t)} ·{' '}
                      {t('Attempts')} {row.attempt_count} {row.last_error}
                    </span>
                    {row.attempts && row.attempts.length > 0 && (
                      <details className='mt-1 text-xs'>
                        <summary>{t('Delivery attempts')}</summary>
                        <ul className='text-muted-foreground mt-1 space-y-0.5 pl-4'>
                          {row.attempts.map((attempt) => (
                            <li key={attempt.number}>
                              #{attempt.number} · {attempt.provider} ·{' '}
                              {closeMailRecipientStatusLabel(
                                attempt.outcome,
                                t
                              )}{' '}
                              · {formatTimestampToDate(attempt.started_at)}{' '}
                              {attempt.provider_message_id}
                            </li>
                          ))}
                        </ul>
                      </details>
                    )}
                  </div>
                  {(row.status === 'failed' || row.status === 'review') &&
                    data.batches.find((b) => b.id === data.batch_id)
                      ?.retry_status !== 'superseded' && (
                      <div className='flex gap-1.5'>
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          disabled={resolve.isPending || !reason.trim()}
                          onClick={() =>
                            resolve.mutate({ row, decision: 'retry' })
                          }
                        >
                          {t('Retry')}
                        </Button>
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          disabled={resolve.isPending || !reason.trim()}
                          onClick={() =>
                            resolve.mutate({ row, decision: 'delivered' })
                          }
                        >
                          {t('Confirm delivered')}
                        </Button>
                      </div>
                    )}
                </div>
              ))}
            </div>
          )}
          <PageSwitcher
            page={page}
            pageSize={20}
            total={data.total}
            onPageChange={setPage}
          />
        </>
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </ContentSection>
  )
}

function siteAuditText(action: string, value: string) {
  // Configuration snapshots can contain arbitrary notices and support links.
  // A mention of refunds does not turn them into legacy financial activity.
  switch (action) {
    case 'adjust':
    case 'brand_update':
    case 'legal_update':
    case 'notice_takedown':
      return value || '-'
    default:
      return financialDisplayText(value, '-')
  }
}

export function SiteAuditCard(props: { audits: SiteAudit[] }) {
  const { t } = useTranslation()
  return (
    <ContentSection title={t('Audit trail')}>
      <StaticDataTable
        tableClassName='min-w-[600px]'
        tableProps={{ 'aria-label': t('Audit trail') }}
        data={props.audits}
        getRowKey={(row) => String(row.id)}
        emptyContent={<EmptyState className='min-h-24' title={t('No data')} />}
        columns={[
          {
            id: 'time',
            header: t('Time'),
            cellClassName: 'whitespace-nowrap tabular-nums',
            cell: (row) => formatTimestampToDate(row.created_at),
          },
          {
            id: 'action',
            header: t('Action'),
            cell: (row) => (
              <span className='text-xs'>
                {financialDisplayText(
                  siteAuditActionLabel(row.action, t),
                  t('Financial adjustment')
                )}
              </span>
            ),
          },
          {
            id: 'operator',
            header: t('Operator'),
            cellClassName: 'tabular-nums',
            cell: (row) =>
              formatUserIdentity(row.operator_id, row.operator_username),
          },
          {
            id: 'change',
            header: t('Change'),
            cell: (row) => (
              <span className='font-mono text-xs break-all'>
                {siteAuditText(row.action, row.old_value)} →{' '}
                {siteAuditText(row.action, row.new_value)}
              </span>
            ),
          },
          {
            id: 'reason',
            header: t('Reason'),
            cell: (row) => siteAuditText(row.action, row.reason),
          },
        ]}
      />
    </ContentSection>
  )
}
