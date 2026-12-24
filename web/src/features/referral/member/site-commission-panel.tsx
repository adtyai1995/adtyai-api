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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { parseUsdUnits } from '@/lib/money-bigint'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { useWithdrawalIntent } from '../shared/use-withdrawal-intent'
import { WithdrawalRecovery } from '../shared/withdrawal-recovery'
import {
  canConvertCommissionToBalance,
  formatCustomerCommissionRef,
  officialCommissionStateLabel,
  officialCommissionStates,
} from './commission-states'
import {
  listSiteCommissions,
  siteCommissionsQueryKey,
  type SiteCommission,
} from './site-commissions-api'
import {
  freeCommissionAmountUnits,
  siteInviteAmountError,
} from './site-invite-withdraw-api'
import { SiteInviteWithdrawPanel } from './site-invite-withdraw-panel'

export type { SiteCommission }

type ApiResponse<T> = { success: boolean; data: T }

async function convertSiteCommission(
  id: number,
  amount: string,
  key: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ converted: boolean }>>(
    `/api/adty/site-commissions/${id}/convert`,
    { amount_usd: amount },
    { headers: { 'Idempotency-Key': key } }
  )
  requireServerSuccess(res.data)
}

/** Moves an amount the inviter types from an available site commission into balance. */
export function SiteCommissionPanel(props: {
  onConverted: () => void
  legacyMode?: boolean
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const allowBalance = useAuthStore(
    (state) => !state.auth.user?.is_team_employee
  )
  const rows = useAuthQuery({
    queryKey: siteCommissionsQueryKey,
    queryFn: listSiteCommissions,
  })
  return (
    <section className='flex flex-col gap-3'>
      <h2 className='text-sm font-medium'>{t('Available commission')}</h2>
      {allowBalance && (
        <p className='text-muted-foreground text-sm'>
          {t('The amount moves from available commission to your balance.')}
        </p>
      )}
      {rows.isPending && <LoadingState />}
      {rows.isError && <ErrorState onRetry={() => void rows.refetch()} />}
      {rows.isSuccess && rows.data.items.length === 0 && <EmptyState />}
      {rows.isSuccess &&
        rows.data.items.map((row) => (
          <CommissionRow
            key={row.id}
            row={row}
            allowBalance={allowBalance}
            onConverted={() => {
              props.onConverted()
              void client.invalidateQueries({
                queryKey: ['adty-site-commissions'],
              })
              void client.invalidateQueries({
                queryKey: ['adty-topup', 'balance'],
              })
            }}
          />
        ))}
      {rows.isSuccess && (rows.data.items.length > 0 || props.legacyMode) && (
        <SiteInviteWithdrawPanel
          rows={rows.data.items}
          netWithdrawableBySite={rows.data.netWithdrawableBySite}
          pendingNegativeBySite={rows.data.pendingNegativeBySite}
          legacyMode={props.legacyMode}
          onChanged={() => {
            props.onConverted()
            void client.invalidateQueries({
              queryKey: ['adty-site-commissions'],
            })
            void client.invalidateQueries({
              queryKey: ['adty-topup', 'balance'],
            })
          }}
        />
      )}
    </section>
  )
}

function CommissionRow(props: {
  row: SiteCommission
  allowBalance: boolean
  onConverted: () => void
}) {
  const { t } = useTranslation()
  const [amount, setAmount] = useState('')
  const intent = useWithdrawalIntent(
    `/api/adty/site-commissions/${props.row.id}/convert`,
    props.row.site_id ?? 0
  )
  const trimmedAmount = amount.trim()
  const amountError = trimmedAmount
    ? siteInviteAmountError(
        t,
        parseUsdUnits(trimmedAmount),
        'balance',
        freeCommissionAmountUnits(props.row, Math.floor(Date.now() / 1000))
      )
    : ''
  const amountValid = trimmedAmount !== '' && !amountError
  const convert = useMutation({
    mutationFn: async () => {
      if (!amountValid) return false
      const key = await intent.prepare({
        amount: trimmedAmount,
        method: 'balance',
      })
      if (!key) return false
      await convertSiteCommission(props.row.id, trimmedAmount, key)
      intent.accept(key)
      return true
    },
    onSuccess: (converted) => {
      if (!converted) return
      setAmount('')
      props.onConverted()
    },
    onError: (error) => handleServerError(error),
  })
  const states = officialCommissionStates(props.row)
  const isFrozenPeriod = props.row.status === 'covered'
  const hasClawedBack =
    Boolean(props.row.clawed_usd) && props.row.clawed_usd !== '0'
  return (
    <div className='flex flex-col gap-2'>
      <p className='text-sm tabular-nums'>
        {formatCustomerCommissionRef(props.row)} · {props.row.amount_usd} USD
      </p>
      {states.length > 0 && (
        <ul className='text-sm tabular-nums'>
          {states.map((item) => {
            const label =
              isFrozenPeriod && item.state === 'on_hold'
                ? t('In freeze period')
                : t(officialCommissionStateLabel(item.state, 'customer'))
            return (
              <li key={item.state}>
                {label}: {item.amount_usd} USD
              </li>
            )
          })}
        </ul>
      )}
      {isFrozenPeriod && props.row.available_at > 0 && (
        <p className='text-muted-foreground text-xs tabular-nums'>
          {t('Expected release')}: {formatTimestamp(props.row.available_at)}
        </p>
      )}
      {hasClawedBack && (
        <ul className='text-muted-foreground text-sm tabular-nums'>
          <li>
            {t('Clawed back')}: {props.row.clawed_usd} USD
          </li>
        </ul>
      )}
      <WithdrawalRecovery
        intent={intent}
        busy={convert.isPending}
        onReset={() => setAmount('')}
        onRecovered={props.onConverted}
      />
      {props.allowBalance &&
        !intent.saved?.accepted &&
        canConvertCommissionToBalance(props.row.status) && (
          <>
            <div className='flex flex-col gap-1'>
              <Label htmlFor={`site-commission-${props.row.id}`}>
                {t('Amount')}
              </Label>
              <Input
                id={`site-commission-${props.row.id}`}
                value={amount}
                inputMode='decimal'
                autoComplete='off'
                aria-invalid={!!amountError}
                aria-describedby={
                  amountError
                    ? `site-commission-${props.row.id}-error`
                    : undefined
                }
                onChange={(event) => setAmount(event.target.value)}
              />
              <FieldError id={`site-commission-${props.row.id}-error`}>
                {amountError}
              </FieldError>
            </div>
            <Button
              type='button'
              variant='outline'
              disabled={convert.isPending || !amountValid}
              onClick={() => convert.mutate()}
            >
              {t('Convert commission to balance')}
            </Button>
          </>
        )}
    </div>
  )
}
