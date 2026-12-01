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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { WithdrawalCancellation } from '@/features/referral/shared/withdrawal-cancellation'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_REFERRAL_ROOT_KEY,
  OWNER_PAGE_SIZE,
  siteOwnerKeys,
} from '@/lib/adty-query-keys'
import { financialDisplayText } from '@/lib/finance-display'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'
import { toSafeAssetOrHttpUrl } from '@/lib/url-validation'
import { cn } from '@/lib/utils'
import { uploadReferralAsset } from '@/lib/withdrawal-shared'

import {
  failClosedSiteCommissionWithdrawal,
  getOwnerCommissionWithdrawals,
  markOwnerCommissionWithdrawalPaid,
  reviewOwnerCommissionWithdrawal,
  uploadOwnerCommissionProof,
} from './commission-withdrawal-api'
import { CommissionWithdrawalDialogs } from './commission-withdrawal-dialogs'
import {
  COMMISSION_WITHDRAWAL_STATUS_OPTIONS,
  commissionWithdrawalStatusLabel,
  commissionWithdrawalStatusVariant,
  formatCommissionPayoutDisplay,
  type CommissionImagePreviewInfo,
  type CommissionWithdrawalRow,
} from './commission-withdrawal-helpers'
import { CommissionWithdrawalPayeeCell } from './commission-withdrawal-payee-cell'

/** The site owner reviews customer invite-commission withdrawals. The platform handles closed sites. */
export function CommissionWithdrawalPanel(
  props: {
    closed?: boolean
    canReview?: boolean
    canPay?: boolean
    status?: string
  } = {}
) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const verification = useSecureVerification()
  const [page, setPage] = useState(1)
  useEffect(() => {
    if (window.location.hash === '#pending') {
      document.querySelector('#pending')?.scrollIntoView()
    }
  }, [])
  const [ownStatus, setStatus] = useState(() =>
    window.location.hash === '#pending' ? 'pending' : 'actionable'
  )
  const status = props.status ?? ownStatus

  const [approving, setApproving] = useState<CommissionWithdrawalRow | null>(
    null
  )
  const [rejecting, setRejecting] = useState<CommissionWithdrawalRow | null>(
    null
  )
  const [paying, setPaying] = useState<CommissionWithdrawalRow | null>(null)
  const [failing, setFailing] = useState<CommissionWithdrawalRow | null>(null)
  const [previewImage, setPreviewImage] =
    useState<CommissionImagePreviewInfo | null>(null)

  const [approveNote, setApproveNote] = useState('')
  const [rejectReason, setRejectReason] = useState('')
  const [txId, setTxId] = useState('')
  const [proof, setProof] = useState('')
  const [failReason, setFailReason] = useState('')
  const proofFileRef = useRef<HTMLInputElement | null>(null)
  const activePayingIdRef = useRef<number | null>(null)

  const resetPayForm = () => {
    setTxId('')
    setProof('')
    if (proofFileRef.current) proofFileRef.current.value = ''
  }

  const openPaying = (row: CommissionWithdrawalRow) => {
    activePayingIdRef.current = row.id
    resetPayForm()
    setPaying(row)
  }

  const closePaying = () => {
    activePayingIdRef.current = null
    setPaying(null)
    resetPayForm()
  }

  const list = useAuthQuery({
    queryKey: props.closed
      ? [
          ...ADMIN_REFERRAL_ROOT_KEY,
          'closed-commission-withdrawals',
          { page, status },
        ]
      : siteOwnerKeys.list('commission-withdrawals', {
          page,
          status,
        }),
    queryFn: () =>
      props.closed
        ? getOwnerCommissionWithdrawals(page, status, true)
        : getOwnerCommissionWithdrawals(page, status),
  })

  // A decision can remove the last request on the current filtered page.
  const total = list.data?.total
  useEffect(() => {
    if (total === undefined) return
    const lastPage = Math.max(1, Math.ceil(total / OWNER_PAGE_SIZE))
    if (page > lastPage) setPage(lastPage)
  }, [page, total])

  const refresh = () => {
    if (props.closed) {
      void client.invalidateQueries({
        queryKey: ADMIN_REFERRAL_ROOT_KEY,
      })
    } else {
      void client.invalidateQueries({ queryKey: siteOwnerKeys.all })
    }
    void invalidateSidebarBadges(client)
  }

  const uploadProof = useMutation({
    mutationFn: (input: { file: File; withdrawalId: number }) =>
      props.closed
        ? uploadReferralAsset(input.file, '/api/user/admin/referral/upload')
        : uploadOwnerCommissionProof(input.file),
    onSuccess: (url, input) => {
      if (activePayingIdRef.current !== input.withdrawalId) {
        return
      }
      setProof(url)
      toast.success(t('Payment proof uploaded'))
    },
    onError: (err) => handleServerError(err),
  })

  const review = useMutation({
    mutationFn: async (input: {
      row: CommissionWithdrawalRow
      approve: boolean
      reason: string
    }) => {
      if (props.closed && input.row.status === 'approved') {
        const securityProof = await verification.requestVerification({
          scope: 'adty.referral.admin.write',
          context: {
            action: 'closed_site_withdrawal.failed',
            target_id: input.row.id,
          },
          title: t('Confirm it is you'),
          description: t(
            'Recording a failed closed-site withdrawal payout requires a fresh verification.'
          ),
        })
        if (!securityProof?.proof_token) return { cancelled: true as const }
        await failClosedSiteCommissionWithdrawal(
          input.row.id,
          input.reason,
          securityProof.proof_token
        )
        return { cancelled: false as const }
      }
      if (props.closed) {
        const securityProof = await verification.requestVerification({
          scope: 'adty.referral.admin.write',
          context: {
            action: 'closed_site_withdrawal.review',
            target_id: input.row.id,
          },
          title: t('Confirm it is you'),
          description: t(
            'Reviewing a closed-site withdrawal requires a fresh verification.'
          ),
        })
        if (!securityProof?.proof_token) return { cancelled: true as const }
        await reviewOwnerCommissionWithdrawal(
          input.row.id,
          input.approve,
          input.reason,
          true,
          securityProof.proof_token
        )
        return { cancelled: false as const }
      }
      const ownerProof = await verification.requestVerification({
        scope: 'site.owner.manage',
        context: {
          action: 'commission_withdrawal.review',
          target: input.row.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Reviewing an invite commission withdrawal requires a fresh verification.'
        ),
      })
      if (!ownerProof?.proof_token) return { cancelled: true as const }
      await reviewOwnerCommissionWithdrawal(
        input.row.id,
        input.approve,
        input.reason,
        false,
        ownerProof.proof_token
      )
      return { cancelled: false as const }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      toast.success(t('Saved successfully'))
      setApproving(null)
      setRejecting(null)
      setFailing(null)
      setApproveNote('')
      setRejectReason('')
      setFailReason('')
      refresh()
    },
    onError: (err) => handleServerError(err),
  })

  const pay = useMutation({
    mutationFn: async (row: CommissionWithdrawalRow) => {
      if (props.closed) {
        const securityProof = await verification.requestVerification({
          scope: 'adty.referral.admin.write',
          context: {
            action: 'closed_site_withdrawal.paid',
            target_id: row.id,
          },
          title: t('Confirm it is you'),
          description: t(
            'Marking a closed-site withdrawal as paid requires a fresh verification.'
          ),
        })
        if (!securityProof?.proof_token) return { cancelled: true as const }
        await markOwnerCommissionWithdrawalPaid(
          row.id,
          txId.trim(),
          proof.trim(),
          true,
          securityProof.proof_token
        )
        return { cancelled: false as const }
      }
      const ownerProof = await verification.requestVerification({
        scope: 'site.owner.manage',
        context: {
          action: 'commission_withdrawal.paid',
          target: row.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Marking an invite commission withdrawal as paid requires a fresh verification.'
        ),
      })
      if (!ownerProof?.proof_token) return { cancelled: true as const }
      await markOwnerCommissionWithdrawalPaid(
        row.id,
        txId.trim(),
        proof.trim(),
        false,
        ownerProof.proof_token
      )
      return { cancelled: false as const }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      toast.success(t('Marked as paid'))
      closePaying()
      refresh()
    },
    onError: (err) => handleServerError(err),
  })

  const rows: CommissionWithdrawalRow[] = list.data?.items ?? []

  const payDisabled =
    !paying ||
    props.canPay === false ||
    pay.isPending ||
    uploadProof.isPending ||
    (!txId.trim() &&
      (paying.method !== 'alipay' ||
        !proof.trim().startsWith('/api/referral-assets/')))

  return (
    <section
      id='pending'
      className={cn(
        'flex flex-col gap-4',
        props.closed && 'border-border mt-6 border-t pt-6'
      )}
      aria-label={t('Invite commission withdrawal')}
    >
      <div className='flex flex-wrap items-start justify-between gap-3'>
        <div className='flex flex-col gap-1'>
          <h3 className='text-[15px] leading-snug font-semibold tracking-tight [word-break:keep-all]'>
            {props.closed
              ? t('Closed-site commission withdrawals')
              : t('Invite commission withdrawal')}
          </h3>
          <p className='text-dim max-w-[80ch] text-[12.5px] leading-relaxed'>
            {props.closed
              ? t('Process withdrawals for closed sites.')
              : t(
                  'The site owner reviews cash withdrawals of invite commission.'
                )}{' '}
            {props.closed
              ? t(
                  'The platform pays the customer offline. Recording payment deducts the closed site’s held funds.'
                )
              : t(
                  'The platform or its authorized payer pays the customer offline. Recording payment releases the site’s hold.'
                )}
          </p>
        </div>
        {props.status === undefined && (
          <NativeSelect
            id='commission-status'
            className='w-52'
            aria-label={t('Status')}
            value={status}
            onChange={(event) => {
              setStatus(event.target.value)
              setPage(1)
            }}
          >
            <NativeSelectOption value='actionable'>
              {t('Awaiting review or payment')}
            </NativeSelectOption>
            <NativeSelectOption value=''>
              {t('All statuses')}
            </NativeSelectOption>
            {COMMISSION_WITHDRAWAL_STATUS_OPTIONS.map((value) => (
              <NativeSelectOption key={value} value={value}>
                {t(commissionWithdrawalStatusLabel(value))}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        )}
      </div>

      {list.isError && <ErrorState onRetry={() => void list.refetch()} />}
      {list.isPending && !list.data ? (
        <LoadingState />
      ) : (
        <>
          <StaticDataTable
            tableClassName='min-w-[1040px]'
            tableProps={{ 'aria-label': t('Invite commission withdrawal') }}
            data={rows}
            getRowKey={(row) => String(row.id)}
            emptyContent={
              <EmptyState
                className='min-h-32'
                title={t('No withdrawals yet')}
              />
            }
            columns={[
              {
                id: 'time',
                header: t('Time'),
                cellClassName: 'tabular-nums whitespace-nowrap',
                cell: (row) => {
                  const createdAt = row.created_at ?? 0
                  const hasTime = createdAt > 0
                  let subtitle: string | null = null
                  if (props.closed && row.site_id) {
                    subtitle = `${t('Site')} #${row.site_id} · #${row.id}`
                  } else if (hasTime) {
                    subtitle = `#${row.id}`
                  }
                  return (
                    <div className='flex flex-col gap-0.5'>
                      <span>
                        {hasTime ? formatTimestamp(createdAt) : `#${row.id}`}
                      </span>
                      {subtitle && (
                        <span className='text-muted-foreground text-xs'>
                          {subtitle}
                        </span>
                      )}
                    </div>
                  )
                },
              },
              {
                id: 'user',
                header: t('User'),
                cellClassName: 'tabular-nums',
                cell: (row) => (
                  <span className='font-medium'>
                    {formatUserIdentity(row.user_id, row.username)}
                  </span>
                ),
              },
              {
                id: 'payee',
                header: t('Pay to'),
                cell: (row) => (
                  <CommissionWithdrawalPayeeCell
                    row={row}
                    onPreviewImage={setPreviewImage}
                  />
                ),
              },
              {
                id: 'amount',
                header: t('Amount'),
                className: 'text-right',
                cellClassName: 'text-right tabular-nums',
                cell: (row) => {
                  const payoutDisplay = formatCommissionPayoutDisplay(
                    row,
                    locale
                  )
                  const requestedDisplay = formatUsd(
                    Number(row.amount_usd || 0),
                    locale,
                    row.method === 'usdt' ? 6 : 2
                  )
                  const hasUsdtFee =
                    row.method === 'usdt' && Number(row.fee_usd || 0) > 0
                  return (
                    <div className='flex flex-col items-end gap-0.5'>
                      <span className='font-semibold'>{payoutDisplay}</span>
                      {payoutDisplay !== requestedDisplay && (
                        <span className='text-muted-foreground text-xs'>
                          {requestedDisplay}
                        </span>
                      )}
                      {hasUsdtFee && (
                        <span className='text-muted-foreground text-xs'>
                          {t('USDT fee (USD)')}: {row.fee_usd}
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
                  const safeProofUrl = row.proof_note
                    ?.trim()
                    .startsWith('/api/referral-assets/')
                    ? toSafeAssetOrHttpUrl(row.proof_note)
                    : null
                  const auditEntries = props.closed
                    ? [
                        {
                          label: t('Legacy decision record'),
                          actor: row.legacy_decision_by,
                          actorUsername: row.legacy_decision_by_username,
                          at: row.legacy_decision_at,
                        },
                        {
                          label: t('Withdrawal reviewer'),
                          actor: row.reviewed_by,
                          actorUsername: row.reviewed_by_username,
                          at: row.reviewed_at,
                        },
                        {
                          label: t('Payment recorded by'),
                          actor: row.paid_by,
                          actorUsername: row.paid_by_username,
                          at: row.paid_at,
                        },
                        {
                          label: t('Failed payout recorded by'),
                          actor: row.failure_by,
                          actorUsername: row.failure_by_username,
                          at: row.failure_at,
                        },
                      ].filter((entry) => Boolean(entry.at))
                    : []
                  return (
                    <div className='flex max-w-xs flex-col items-start gap-1'>
                      <StatusBadge
                        label={t(commissionWithdrawalStatusLabel(row.status))}
                        variant={commissionWithdrawalStatusVariant(row.status)}
                        copyable={false}
                      />
                      {row.status === 'pending' &&
                        (row.can_cancel || row.cancel_deadline > 0) && (
                          <div className='text-muted-foreground text-xs [&_span]:text-xs'>
                            <WithdrawalCancellation state={row} />
                          </div>
                        )}
                      {row.status === 'paid' && row.tx_id && (
                        <span className='text-muted-foreground font-mono text-xs break-all'>
                          {row.tx_id}
                        </span>
                      )}
                      {row.status === 'paid' && row.proof_note && (
                        <div className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                          {safeProofUrl ? (
                            <button
                              type='button'
                              className='inline-flex cursor-zoom-in items-center gap-1.5 rounded-md border bg-white p-1 text-xs transition hover:opacity-80'
                              aria-label={t('Preview payment proof')}
                              onClick={() =>
                                setPreviewImage({
                                  url: safeProofUrl,
                                  title: t('Payment proof'),
                                  description: formatUserIdentity(
                                    row.user_id,
                                    row.username
                                  ),
                                })
                              }
                            >
                              <img
                                src={safeProofUrl}
                                alt={t('Payment proof')}
                                className='h-8 w-8 rounded object-contain'
                              />
                              <span className='text-foreground pr-1'>
                                {t('Payment proof')}
                              </span>
                            </button>
                          ) : (
                            <span className='break-words'>
                              {row.proof_note}
                            </span>
                          )}
                        </div>
                      )}
                      {financialDisplayText(row.reject_reason) && (
                        <span className='text-destructive/90 text-xs break-words'>
                          {row.reject_reason}
                        </span>
                      )}
                      {auditEntries.map(
                        ({ label, actor, actorUsername, at }) => (
                          <span
                            key={label}
                            className='text-muted-foreground text-[11px] tabular-nums'
                          >
                            {label}{' '}
                            {actor || actorUsername?.trim()
                              ? formatUserIdentity(actor, actorUsername)
                              : t('Unknown')}{' '}
                            · {formatTimestamp(Number(at))}
                          </span>
                        )
                      )}
                    </div>
                  )
                },
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row) => (
                  <div className='flex flex-wrap justify-end gap-1.5'>
                    {props.canReview !== false &&
                      row.status === 'pending' &&
                      row.method !== 'balance' && (
                        <>
                          <Button
                            size='sm'
                            disabled={review.isPending || verification.isActive}
                            onClick={() => {
                              setApproveNote('')
                              setApproving(row)
                            }}
                          >
                            {t('Approve')}
                          </Button>
                          <Button
                            size='sm'
                            variant='outline'
                            disabled={review.isPending || verification.isActive}
                            onClick={() => {
                              setRejectReason('')
                              setRejecting(row)
                            }}
                          >
                            {t('Reject')}
                          </Button>
                        </>
                      )}
                    {row.status === 'approved' && props.canPay !== false && (
                      <>
                        <Button
                          size='sm'
                          disabled={pay.isPending || verification.isActive}
                          onClick={() => openPaying(row)}
                        >
                          {t('Mark as paid')}
                        </Button>
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={review.isPending || verification.isActive}
                          onClick={() => {
                            setFailReason('')
                            setFailing(row)
                          }}
                        >
                          {t('Confirm failed payout')}
                        </Button>
                      </>
                    )}
                  </div>
                ),
              },
            ]}
          />
          {list.data && (
            <PageSwitcher
              page={page}
              total={list.data.total}
              pageSize={OWNER_PAGE_SIZE}
              onPageChange={setPage}
            />
          )}
        </>
      )}

      <CommissionWithdrawalDialogs
        locale={locale}
        approving={verification.isActive ? null : approving}
        rejecting={verification.isActive ? null : rejecting}
        paying={verification.isActive ? null : paying}
        failing={verification.isActive ? null : failing}
        previewImage={verification.isActive ? null : previewImage}
        approveNote={approveNote}
        rejectReason={rejectReason}
        txId={txId}
        proof={proof}
        failReason={failReason}
        proofFileRef={proofFileRef}
        reviewPending={review.isPending || verification.isActive}
        payPending={pay.isPending || verification.isActive}
        uploadPending={uploadProof.isPending}
        payDisabled={payDisabled || verification.isActive}
        onApproveNoteChange={setApproveNote}
        onRejectReasonChange={setRejectReason}
        onTxIdChange={setTxId}
        onProofChange={setProof}
        onFailReasonChange={setFailReason}
        onCloseApproving={() => {
          if (!review.isPending && !verification.isActive) setApproving(null)
        }}
        onCloseRejecting={() => {
          if (!review.isPending && !verification.isActive) setRejecting(null)
        }}
        onClosePaying={() => {
          if (!pay.isPending && !verification.isActive) closePaying()
        }}
        onCloseFailing={() => {
          if (!review.isPending && !verification.isActive) setFailing(null)
        }}
        onClosePreview={() => setPreviewImage(null)}
        onPreviewImage={setPreviewImage}
        onConfirmApprove={(row) =>
          review.mutate({ row, approve: true, reason: approveNote.trim() })
        }
        onConfirmReject={(row) =>
          review.mutate({ row, approve: false, reason: rejectReason.trim() })
        }
        onConfirmPay={(row) => pay.mutate(row)}
        onConfirmFail={(row) =>
          review.mutate({ row, approve: false, reason: failReason.trim() })
        }
        onUploadProof={(file, withdrawalId) =>
          uploadProof.mutate({ file, withdrawalId })
        }
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </section>
  )
}
