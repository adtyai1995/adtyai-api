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
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { api, securityProofConfig } from '@/lib/api'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { formatUsd, formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorMessage,
  getServerErrorStatus,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

const BASE = '/api/adty/admin/task-billing-reviews'
const PAGE_SIZE = 20
const MAX_QUOTA = 2_147_483_647

type Target = { task_id: number; operation_key: string }
type Resolution = {
  decision: 'settle' | 'refund'
  final_quota: number
  idempotency_key: string
  actual_quota?: number
  applied_quota?: number
  token_applied_quota?: number
  shortfall?: number
  fund_batch_gap?: number
  audit_event_id?: string
}
type Review = Target & {
  user_id: number
  platform: string
  status: string
  quota: number
  review_reason: string
  fingerprint: string
  resolution?: Resolution
  operations?: {
    kind: string
    actual_quota: number
  }[]
}
type ResolveBody = Target & {
  decision: 'settle' | 'refund'
  final_quota: number
  reason: string
  evidence: string
  expected_fingerprint: string
  idempotency_key: string
}

function requireRoot(userId: number): void {
  const user = useAuthStore.getState().auth.user
  if (user?.id !== userId || user.role !== ROLE.SUPER_ADMIN) {
    throw new Error('No permission to perform this action')
  }
}

function targetFor(row: Target): Target {
  return row.task_id > 0
    ? { task_id: row.task_id, operation_key: '' }
    : { task_id: 0, operation_key: row.operation_key }
}

async function readReview(target: Target, userId: number): Promise<Review> {
  requireRoot(userId)
  const response = await api.get<{ success: boolean; data: Review }>(
    `${BASE}/detail`,
    {
      params:
        target.task_id > 0
          ? { task_id: target.task_id }
          : { operation_key: target.operation_key },
    }
  )
  requireRoot(userId)
  return requireServerSuccess(response.data).data
}

function quotaFromUsd(value: string): number | null {
  const units = parseUsdUnits(value, { allowNegative: false })
  // One quota is exactly 200 units of the shared 1e8 USD representation.
  if (
    units === null ||
    units % 200n !== 0n ||
    units / 200n > BigInt(MAX_QUOTA)
  ) {
    return null
  }
  return Number(units / 200n)
}

function usdFromQuota(quota: number): string {
  return formatUsdUnits(BigInt(quota) * 200n)
}

function isMidjourney(platform: string): boolean {
  return ['mj', 'midjourney'].includes(platform.toLowerCase())
}

function midjourneySettlementQuota(review: Review): number {
  const initial = review.operations?.find(
    (operation) =>
      operation.kind === 'request' || operation.kind === 'mj_charge'
  )
  if (initial && initial.actual_quota > 0) {
    return initial.actual_quota
  }
  return review.quota
}

function allowedDecision(
  status: string,
  decision: 'settle' | 'refund'
): boolean {
  return (
    !(status === 'SUCCESS' && decision === 'refund') &&
    !(status === 'FAILURE' && decision === 'settle')
  )
}

export function TaskBillingReviewPanel() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const [page, setPage] = useState(1)
  const [reviewing, setReviewing] = useState<Review | null>(null)
  const query = useAuthQuery({
    queryKey: ['recharge-audit', 'task-billing-reviews', page],
    enabled: user?.role === ROLE.SUPER_ADMIN,
    queryFn: async () => {
      requireRoot(user?.id ?? 0)
      const response = await api.get<{
        success: boolean
        data: { items: Review[] }
      }>(BASE, {
        params: { p: page, page_size: PAGE_SIZE },
      })
      return requireServerSuccess(response.data).data
    },
  })
  const rows = Array.isArray(query.data?.items) ? query.data.items : []
  if (user?.role !== ROLE.SUPER_ADMIN) return null
  return (
    <>
      <ContentSection title={t('Task billing reviews')}>
        {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
        {query.isPending ? (
          <LoadingState />
        ) : (
          <>
            <StaticDataTable
              tableProps={{ 'aria-label': t('Task billing reviews') }}
              data={rows}
              getRowKey={(row) => `${row.task_id}:${row.operation_key}`}
              emptyContent={<EmptyState title={t('Nothing to review')} />}
              columns={[
                {
                  id: 'task',
                  header: t('Task'),
                  cell: (row) =>
                    row.task_id > 0 ? row.task_id : row.operation_key,
                },
                {
                  id: 'user',
                  header: t('Customer'),
                  cell: (row) => formatUserIdentity(row.user_id),
                },
                {
                  id: 'platform',
                  header: t('Platform'),
                  cell: (row) => row.platform,
                },
                {
                  id: 'status',
                  header: t('Status'),
                  cell: (row) => row.status,
                },
                {
                  id: 'amount',
                  header: t('Current recorded amount'),
                  cell: (row) => formatUsd(row.quota / 500_000, locale, 6),
                },
                {
                  id: 'reason',
                  header: t('Reason'),
                  cell: (row) => row.review_reason,
                },
                {
                  id: 'actions',
                  header: t('Actions'),
                  cell: (row) => (
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => setReviewing(row)}
                    >
                      {t('Review')}
                    </Button>
                  ),
                },
              ]}
            />
            <div className='flex justify-end gap-2'>
              <Button
                variant='outline'
                size='sm'
                disabled={page <= 1 || query.isFetching}
                onClick={() => setPage((value) => value - 1)}
              >
                {t('Previous')}
              </Button>
              <Button
                variant='outline'
                size='sm'
                disabled={rows.length < PAGE_SIZE || query.isFetching}
                onClick={() => setPage((value) => value + 1)}
              >
                {t('Next')}
              </Button>
            </div>
          </>
        )}
      </ContentSection>
      {reviewing && (
        <TaskBillingReviewDialog
          key={`${user.id}:${reviewing.task_id}:${reviewing.operation_key}`}
          row={reviewing}
          userId={user.id}
          onClose={() => setReviewing(null)}
        />
      )}
    </>
  )
}

function TaskBillingReviewDialog(props: {
  row: Review
  userId: number
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const target = targetFor(props.row)
  const slot = `adty-task-billing-review:${props.userId}:${target.task_id || target.operation_key}`
  const [view, setView] = useState<Review | null>(null)
  const [decision, setDecision] = useState<'settle' | 'refund' | ''>('')
  const [amount, setAmount] = useState(usdFromQuota(props.row.quota))
  const [reason, setReason] = useState('')
  const [evidence, setEvidence] = useState('')
  const [confirmation, setConfirmation] = useState<ResolveBody | null>(null)
  const [notice, setNotice] = useState('')
  const [recorded, setRecorded] = useState<Resolution | null>(null)
  const submitted = useRef<ResolveBody | null>(null)
  const [uncertain, setUncertain] = useState(() => {
    try {
      return localStorage.getItem(slot) !== null
    } catch {
      return true
    }
  })
  const detail = useAuthQuery({
    queryKey: ['recharge-audit', 'task-billing-review-detail', target],
    queryFn: () => readReview(target, props.userId),
    staleTime: 0,
    refetchOnWindowFocus: false,
  })
  const current = view ?? detail.data
  const resolution = recorded ?? current?.resolution
  const fixedAmount = current && isMidjourney(current.platform)
  let amountInput = amount
  if (fixedAmount && current) {
    amountInput = usdFromQuota(midjourneySettlementQuota(current))
  }
  if (decision === 'refund') amountInput = '0'
  const finalQuota = quotaFromUsd(amountInput)
  const ready = Boolean(
    current &&
    !resolution &&
    decision &&
    allowedDecision(current.status, decision) &&
    finalQuota !== null &&
    reason.trim() &&
    evidence.trim() &&
    new TextEncoder().encode(reason.trim()).length <= 1024 &&
    new TextEncoder().encode(evidence.trim()).length <= 1024
  )

  const refresh = async () => {
    const latest = await readReview(target, props.userId)
    setView(latest)
    if (latest.resolution) finish(latest.resolution)
    return latest
  }
  const clearIntent = () => {
    try {
      localStorage.removeItem(slot)
    } catch {
      /* The recorded decision remains authoritative. */
    }
  }
  const finish = (result: Resolution) => {
    setRecorded(result)
    setUncertain(false)
    setConfirmation(null)
    clearIntent()
    void client.invalidateQueries({
      queryKey: ['recharge-audit', 'task-billing-reviews'],
    })
  }
  const conflict = () => {
    setConfirmation(null)
    setNotice(
      t('Task facts changed. Review the latest details and confirm again.')
    )
  }
  const mutation = useMutation({
    mutationFn: async (action: 'prepare' | 'submit' | 'check') => {
      requireRoot(props.userId)
      setNotice('')
      if (action === 'check') {
        const latest = await refresh()
        if (!latest.resolution) {
          setUncertain(false)
          setNotice(
            t(
              'No recorded resolution. Confirm again to retry with the same request number.'
            )
          )
        }
        return
      }
      if (action === 'prepare') {
        if (!ready || uncertain || !decision || finalQuota === null) return
        const latest = await refresh()
        if (latest.resolution) return
        if (!allowedDecision(latest.status, decision)) {
          conflict()
          return
        }
        const checkedQuota = decision === 'refund' ? 0 : finalQuota
        if (
          isMidjourney(latest.platform) &&
          decision === 'settle' &&
          checkedQuota !== midjourneySettlementQuota(latest)
        ) {
          conflict()
          return
        }
        setConfirmation({
          task_id: target.task_id,
          operation_key: target.operation_key,
          decision,
          final_quota: checkedQuota,
          reason: reason.trim(),
          evidence: evidence.trim(),
          expected_fingerprint: latest.fingerprint,
          idempotency_key: '',
        })
        return
      }
      if (!confirmation || uncertain) return
      const latest = await refresh()
      if (latest.resolution) return
      if (
        latest.fingerprint !== confirmation.expected_fingerprint ||
        !allowedDecision(latest.status, confirmation.decision)
      ) {
        conflict()
        return
      }
      let key: string
      try {
        key = localStorage.getItem(slot) ?? crypto.randomUUID()
        localStorage.setItem(slot, key)
        if (localStorage.getItem(slot) !== key) {
          throw new Error('storage unavailable')
        }
      } catch {
        setConfirmation(null)
        setNotice(t('Cannot save the request number. No decision was sent.'))
        return
      }
      const body = submitted.current ?? {
        ...confirmation,
        idempotency_key: key,
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.task_billing_resolve',
        context: body,
        title: t('Confirm it is you'),
        description: t('Resolving task billing requires fresh verification.'),
      })
      if (!proof?.proof_token) {
        setConfirmation(null)
        return
      }
      requireRoot(props.userId)
      submitted.current = body
      setConfirmation(null)
      try {
        const response = await api.post<{ success: boolean; data: Resolution }>(
          `${BASE}/resolve`,
          body,
          securityProofConfig(proof.proof_token)
        )
        requireServerSuccess(response.data)
        finish(response.data.data?.decision ? response.data.data : body)
      } catch (error) {
        const status = getServerErrorStatus(error)
        if (status === 409) {
          submitted.current = null
          clearIntent()
          conflict()
          await refresh()
          return
        }
        if (status !== undefined && status >= 400 && status < 500) {
          submitted.current = null
          clearIntent()
          throw error
        }
        setUncertain(true)
        setNotice(
          t(
            'The result is unknown. Check the previous request before continuing.'
          )
        )
        try {
          await refresh()
        } catch {
          /* Keep the request number and block a new decision. */
        }
      }
    },
    onError: (error) => {
      setConfirmation(null)
      setNotice(getServerErrorMessage(error, t('Failed to load data')))
    },
  })
  const busy = mutation.isPending || verification.isActive
  const locked =
    busy || uncertain || submitted.current !== null || Boolean(resolution)
  const usd = (quota: number) => formatUsd(quota / 500_000, locale, 6)
  return (
    <>
      <Dialog
        open={!verification.isActive && !confirmation}
        onOpenChange={(open) => {
          if (!open && !busy) props.onClose()
        }}
        title={t('Resolve task billing')}
        bodyClassName='space-y-4'
        footer={
          <>
            <Button variant='outline' disabled={busy} onClick={props.onClose}>
              {t('Close')}
            </Button>
            {uncertain && !resolution ? (
              <Button disabled={busy} onClick={() => mutation.mutate('check')}>
                {t('Check previous request')}
              </Button>
            ) : null}
            {!resolution && !uncertain ? (
              <Button
                variant='brand'
                disabled={!ready || busy}
                onClick={() => mutation.mutate('prepare')}
              >
                {t('Save review')}
              </Button>
            ) : null}
          </>
        }
      >
        {detail.isPending && <LoadingState />}
        {detail.isError && <ErrorState onRetry={() => void detail.refetch()} />}
        {notice && !resolution && (
          <p role='alert' className='text-destructive text-sm'>
            {notice}
          </p>
        )}
        {current && (
          <>
            <dl className='grid grid-cols-2 gap-2 text-sm'>
              <dt>{t('Task')}</dt>
              <dd className='break-all'>
                {target.task_id || target.operation_key}
              </dd>
              <dt>{t('Current recorded amount')}</dt>
              <dd className='tabular-nums'>{usd(current.quota)}</dd>
              <dt>{t('Status')}</dt>
              <dd>{current.status}</dd>
            </dl>
            {resolution ? (
              <section className='space-y-2 text-sm'>
                <h3 className='font-medium'>
                  {t('Billing resolution recorded')}
                </h3>
                <p>
                  {t(
                    resolution.decision === 'settle'
                      ? 'Settle task'
                      : 'Refund task'
                  )}
                </p>
                <dl className='grid grid-cols-2 gap-2'>
                  <dt>{t('Verified amount (USD)')}</dt>
                  <dd>{usd(resolution.final_quota)}</dd>
                  <dt>{t('Actual charged (USD)')}</dt>
                  <dd>
                    {resolution.applied_quota === undefined
                      ? '—'
                      : usd(resolution.applied_quota)}
                  </dd>
                  <dt>{t('Shortfall (USD)')}</dt>
                  <dd>
                    {resolution.shortfall === undefined
                      ? '—'
                      : usd(resolution.shortfall)}
                  </dd>
                  <dt>{t('API key charged (USD)')}</dt>
                  <dd>
                    {resolution.token_applied_quota === undefined
                      ? '—'
                      : usd(resolution.token_applied_quota)}
                  </dd>
                  <dt>{t('Fund batch gap (USD)')}</dt>
                  <dd>
                    {resolution.fund_batch_gap === undefined
                      ? '—'
                      : usd(resolution.fund_batch_gap)}
                  </dd>
                  <dt>{t('Audit event ID')}</dt>
                  <dd className='break-all'>
                    {resolution.audit_event_id ?? '—'}
                  </dd>
                </dl>
              </section>
            ) : (
              <fieldset disabled={locked} className='space-y-4'>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-decision`}>
                    {t('Review outcome')}
                  </Label>
                  <NativeSelect
                    id={`${id}-decision`}
                    value={decision}
                    onChange={(event) =>
                      setDecision(
                        event.target.value as 'settle' | 'refund' | ''
                      )
                    }
                  >
                    <NativeSelectOption value=''>
                      {t('Choose')}
                    </NativeSelectOption>
                    <NativeSelectOption
                      value='settle'
                      disabled={current.status === 'FAILURE'}
                    >
                      {t('Settle task')}
                    </NativeSelectOption>
                    <NativeSelectOption
                      value='refund'
                      disabled={current.status === 'SUCCESS'}
                    >
                      {t('Refund task')}
                    </NativeSelectOption>
                  </NativeSelect>
                </div>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-amount`}>
                    {t('Final amount (USD)')}
                  </Label>
                  <Input
                    id={`${id}-amount`}
                    inputMode='decimal'
                    value={amountInput}
                    readOnly={fixedAmount || decision === 'refund'}
                    onChange={(event) => setAmount(event.target.value)}
                  />
                </div>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-reason`}>
                    {t('Reason (required)')}
                  </Label>
                  <Textarea
                    id={`${id}-reason`}
                    value={reason}
                    onChange={(event) => setReason(event.target.value)}
                  />
                </div>
                <div className='space-y-2'>
                  <Label htmlFor={`${id}-evidence`}>
                    {t('Evidence (required)')}
                  </Label>
                  <Textarea
                    id={`${id}-evidence`}
                    value={evidence}
                    onChange={(event) => setEvidence(event.target.value)}
                  />
                </div>
              </fieldset>
            )}
          </>
        )}
      </Dialog>
      <ConfirmDialog
        open={Boolean(confirmation) && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !busy) setConfirmation(null)
        }}
        title={t('Confirm task billing resolution')}
        desc={
          <p>
            {confirmation && (
              <>
                {t(
                  confirmation.decision === 'settle'
                    ? 'Settle task'
                    : 'Refund task'
                )}{' '}
                · {usd(confirmation.final_quota)}
              </>
            )}
          </p>
        }
        disabled={busy}
        isLoading={busy}
        handleConfirm={() => mutation.mutate('submit')}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
