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
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { isPositiveDecimalUsd } from '@/lib/money-bigint'
import { requireServerSuccess } from '@/lib/server-error-message'

import { useWithdrawalIntent } from '../shared/use-withdrawal-intent'
import { WithdrawalRecovery } from '../shared/withdrawal-recovery'
import {
  canConvertCommissionToBalance,
  formatCustomerCommissionRef,
  officialCommissionStateLabel,
  officialCommissionStates,
  type OfficialCommissionStateAmount,
} from './commission-states'
import { SiteInviteWithdrawPanel } from './site-invite-withdraw-panel'

export type SiteCommission = {
  site_id?: number
  id: number
  trade_no: string
  display_ref?: string
  status: string
  amount_usd: string
  rate: string
  clawed_usd: string
  converted_usd: string
  converted_clawed_usd?: string
  withdrawn_usd: string
  frozen_usd?: string
  pending_withdrawal_usd?: string
  withdrawable_usd?: string
  recovery_usd?: string
  available_at: number
  official_states?: OfficialCommissionStateAmount[]
}

type ApiResponse<T> = { success: boolean; data: T }

type SiteCommissionListResult = {
  items: SiteCommission[]
  netWithdrawableBySite: Record<string, string>
  pendingNegativeBySite: Record<string, string>
}

async function listSiteCommissions(): Promise<SiteCommissionListResult> {
  const res = await api.get<
    ApiResponse<{
      items?: SiteCommission[]
      net_withdrawable_by_site?: Record<string, string>
      pending_negative_by_site?: Record<string, string>
    }>
  >('/api/adty/site-commissions')
  const data = requireServerSuccess(res.data).data
  return {
    items: data.items ?? [],
    netWithdrawableBySite: data.net_withdrawable_by_site ?? {},
    pendingNegativeBySite: data.pending_negative_by_site ?? {},
  }
}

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
  const rows = useAuthQuery({
    queryKey: ['adty-site-commissions'],
    queryFn: listSiteCommissions,
  })
  return (
    <section className='flex flex-col gap-3'>
      <h2 className='text-sm font-medium'>{t('Available commission')}</h2>
      <p className='text-muted-foreground text-sm'>
        {t('The amount moves from available commission to your balance.')}
      </p>
      {rows.isPending && <LoadingState />}
      {rows.isError && <ErrorState onRetry={() => void rows.refetch()} />}
      {rows.isSuccess && rows.data.items.length === 0 && <EmptyState />}
      {rows.isSuccess &&
        rows.data.items.map((row) => (
          <CommissionRow
            key={row.id}
            row={row}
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
      {rows.isSuccess && rows.data.items.length > 0 && (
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
  onConverted: () => void
}) {
  const { t } = useTranslation()
  const [amount, setAmount] = useState('')
  const intent = useWithdrawalIntent(
    `/api/adty/site-commissions/${props.row.id}/convert`,
    props.row.site_id ?? 0
  )
  const trimmedAmount = amount.trim()
  const amountValid = isPositiveDecimalUsd(trimmedAmount, 8)
  const convert = useMutation({
    mutationFn: async () => {
      if (!isPositiveDecimalUsd(trimmedAmount, 8)) return false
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
  const hasClawedBack =
    Boolean(props.row.clawed_usd) && props.row.clawed_usd !== '0'
  return (
    <div className='flex flex-col gap-2'>
      <p className='text-sm tabular-nums'>
        {formatCustomerCommissionRef(props.row)} · {props.row.amount_usd} USD
      </p>
      {states.length > 0 && (
        <ul className='text-sm tabular-nums'>
          {states.map((item) => (
            <li key={item.state}>
              {t(officialCommissionStateLabel(item.state, 'customer'))}:{' '}
              {item.amount_usd} USD
            </li>
          ))}
        </ul>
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
      {!intent.saved?.accepted &&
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
                onChange={(event) => setAmount(event.target.value)}
              />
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
