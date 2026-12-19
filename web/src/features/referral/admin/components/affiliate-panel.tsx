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
import { isAxiosError } from 'axios'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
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
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  ADMIN_REFERRAL_PAGE_SIZE,
  adminReferralKeys,
  getAffiliates,
  updateAffiliate,
  type AdminReferralAffiliate,
  type AffiliateAction,
} from '../api'

export function AffiliatePanel(props: {
  canAdjust: boolean
  onViewCommissions?: (affiliate: AdminReferralAffiliate) => void
}) {
  const { t } = useTranslation()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [page, setPage] = useState(1)
  const [keyword, setKeyword] = useState('')
  const [search, setSearch] = useState('')
  const [editing, setEditing] = useState<AdminReferralAffiliate | null>(null)
  const [rate, setRate] = useState('')
  const [amount, setAmount] = useState('')
  const [reason, setReason] = useState('')
  const adjustIntentRef = useRef<{ signature: string; key: string } | null>(
    null
  )

  const openEditing = (row: AdminReferralAffiliate) => {
    setEditing(row)
    setRate(
      row.rate_override === null || row.rate_override === undefined
        ? ''
        : String(row.rate_override)
    )
    setAmount('')
    setReason('')
    adjustIntentRef.current = null
  }

  const closeEditing = () => {
    setEditing(null)
    setRate('')
    setAmount('')
    setReason('')
    adjustIntentRef.current = null
  }

  const params = {
    p: page,
    keyword: search,
  }
  const query = useAuthQuery({
    queryKey: adminReferralKeys.list('affiliates', params),
    queryFn: () => getAffiliates(params),
  })
  const done = () => {
    toast.success(t('Saved successfully'))
    closeEditing()
    void queryClient.invalidateQueries({ queryKey: adminReferralKeys.all })
    void invalidateSidebarBadges(queryClient)
  }

  // An empty own rate goes back to the default rate.
  const trimmedRate = rate.trim()
  const ownRate = trimmedRate === '' ? null : Number(trimmedRate)
  const rateInvalid =
    ownRate !== null &&
    (!Number.isFinite(ownRate) || ownRate < 0 || ownRate > 100)

  const update = useMutation({
    mutationFn: async (input: {
      affiliate: AdminReferralAffiliate
      action: AffiliateAction
    }) => {
      const trimmedAmount = amount.trim()
      const trimmedReason = reason.trim()
      let adjustKey: string | undefined
      if (input.action === 'adjust') {
        if (!isRoot) {
          throw new Error(t('No permission to perform this action'))
        }
        const signature = JSON.stringify([
          input.affiliate.id,
          input.affiliate.user_id,
          trimmedAmount,
          trimmedReason,
        ])
        if (adjustIntentRef.current?.signature !== signature) {
          adjustIntentRef.current = {
            signature,
            key: createIdempotencyKey(),
          }
        }
        adjustKey = adjustIntentRef.current.key
      }
      const proof = await verification.requestVerification({
        scope: 'adty.referral.admin.write',
        context: {
          action: 'affiliate.update',
          target_id: input.affiliate.user_id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Updating an affiliate account requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return { cancelled: true as const }
      await updateAffiliate(
        input.affiliate.user_id,
        {
          action: input.action,
          rate: input.action === 'rate' ? ownRate : undefined,
          amount: input.action === 'adjust' ? trimmedAmount : undefined,
          reason: trimmedReason,
          idempotency_key: adjustKey,
        },
        proof.proof_token
      )
      return { cancelled: false as const }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      done()
    },
    onError: (err) => {
      if (isAxiosError(err) && err.response?.status === 409) {
        adjustIntentRef.current = null
      }
      handleServerError(err)
    },
  })
  const busy = update.isPending || verification.isActive
  const act = (affiliate: AdminReferralAffiliate, action: AffiliateAction) => {
    if (busy) return
    if (action === 'rate' && rateInvalid) return
    if (action === 'adjust' && !isRoot) return
    update.mutate({ affiliate, action })
  }

  if (query.isError && !query.data) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }

  return (
    <div className='flex flex-col gap-3'>
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      <form
        className='flex gap-2'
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
      </form>
      <StaticDataTable
        tableClassName='min-w-[900px]'
        tableProps={{ 'aria-label': t('Affiliates') }}
        data={query.data?.items ?? []}
        getRowKey={(row) => String(row.id)}
        emptyContent={<EmptyState className='min-h-32' title={t('No data')} />}
        columns={[
          {
            id: 'user',
            header: t('User'),
            cellClassName: 'tabular-nums',
            cell: (row) => formatUserIdentity(row.user_id, row.username),
          },
          {
            id: 'code',
            header: t('Invite code'),
            cell: (row) => <span className='font-mono'>{row.invite_code}</span>,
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
            id: 'state',
            header: t('Status'),
            cell: (row) => (
              <ReferralAffiliateStateBadges
                status={row.status}
                settlementEnabled={row.settlement_enabled}
                withdrawalEnabled={row.withdrawal_enabled}
                runsResellerSite={row.site_owner_since > 0}
              />
            ),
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
                {props.onViewCommissions && (
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => props.onViewCommissions?.(row)}
                  >
                    {t('View commissions')}
                  </Button>
                )}
                {props.canAdjust && (
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => openEditing(row)}
                  >
                    {t('Adjust')}
                  </Button>
                )}
              </div>
            ),
          },
        ]}
      />
      <PageSwitcher
        page={page}
        total={query.data?.total ?? 0}
        pageSize={ADMIN_REFERRAL_PAGE_SIZE}
        onPageChange={setPage}
      />

      <Dialog
        open={editing !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !busy) closeEditing()
        }}
        title={t('Adjust affiliate')}
        description={
          editing
            ? `${formatUserIdentity(editing.user_id, editing.username)} · ${editing.invite_code}`
            : ''
        }
      >
        {editing && (
          <div className='space-y-5'>
            <div className='space-y-2'>
              <Label htmlFor='adjust-reason'>{t('Reason')}</Label>
              <Input
                id='adjust-reason'
                value={reason}
                disabled={busy}
                onChange={(event) => setReason(event.target.value)}
              />
            </div>
            <div className='space-y-1.5'>
              <div className='flex items-end gap-2'>
                <div className='flex-1 space-y-2'>
                  <Label htmlFor='adjust-rate'>
                    {t('Own rate (%), empty for the default')}
                  </Label>
                  <Input
                    id='adjust-rate'
                    type='number'
                    min={0}
                    max={100}
                    step='0.01'
                    disabled={busy}
                    aria-invalid={rateInvalid}
                    value={rate}
                    onChange={(event) => setRate(event.target.value)}
                  />
                </div>
                <Button
                  type='button'
                  disabled={busy || rateInvalid}
                  onClick={() => act(editing, 'rate')}
                >
                  {t('Set rate')}
                </Button>
              </div>
              {rateInvalid && (
                <p role='alert' className='text-destructive text-xs'>
                  {t('The rate must be between 0 and 100')}
                </p>
              )}
            </div>
            {isRoot && (
              <div className='flex items-end gap-2'>
                <div className='flex-1 space-y-2'>
                  <Label htmlFor='adjust-amount'>
                    {t('Adjust withdrawable (USD, negative to deduct)')}
                  </Label>
                  <Input
                    id='adjust-amount'
                    type='number'
                    step='0.01'
                    disabled={busy}
                    value={amount}
                    onChange={(event) => setAmount(event.target.value)}
                  />
                </div>
                <Button
                  type='button'
                  variant='brand'
                  disabled={
                    busy || amount.trim() === '' || reason.trim() === ''
                  }
                  onClick={() => act(editing, 'adjust')}
                >
                  {t('Apply')}
                </Button>
              </div>
            )}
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
                  disabled={busy}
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
                  disabled={busy}
                  onClick={() =>
                    act(
                      editing,
                      editing.settlement_enabled
                        ? 'freeze_settlement'
                        : 'restore_settlement'
                    )
                  }
                >
                  {editing.settlement_enabled
                    ? t('Freeze settlement')
                    : t('Restore settlement')}
                </Button>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={busy}
                  onClick={() =>
                    act(
                      editing,
                      editing.withdrawal_enabled
                        ? 'freeze_withdrawal'
                        : 'restore_withdrawal'
                    )
                  }
                >
                  {editing.withdrawal_enabled
                    ? t('Freeze withdrawals')
                    : t('Restore withdrawals')}
                </Button>
                {editing.site_owner_since > 0 && (
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={busy}
                    onClick={() => act(editing, 'restore_referral')}
                  >
                    {t('Restore referral commission')}
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
