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
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { USDTNetworkFeeFields } from '@/components/settings/usdt-network-fee-fields'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { handleServerError } from '@/lib/handle-server-error'
import { parseUsdUnits } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { canonicalWithdrawNetworks } from '@/lib/withdrawal-shared'
import { useAuthStore } from '@/stores/auth-store'

import { getAdminWithdrawRules, saveAdminWithdrawRules } from '../api'

function isValidDecimal(raw: string, allowZero: boolean): boolean {
  const trimmed = raw.trim()
  if (!/^\d{1,12}(?:\.\d{1,8})?$/.test(trimmed)) return false
  const units = parseUsdUnits(trimmed)
  if (units === null) return false
  return allowZero ? units >= 0n : units > 0n
}

export function WithdrawRulesPanel() {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const isRoot =
    useAuthStore((state) => state.auth.user?.role) === ROLE.SUPER_ADMIN
  const current = useAuthQuery({
    queryKey: ['admin-site-withdraw-rules'],
    queryFn: getAdminWithdrawRules,
    enabled: isRoot,
  })
  const [draft, setDraft] =
    useState<Awaited<ReturnType<typeof getAdminWithdrawRules>>>()
  const rules = draft ?? current.data
  const networks = canonicalWithdrawNetworks(rules?.networks)
  const networkFees = rules?.usdt_network_fees ?? {}
  const minValue = (rules?.min_usd ?? '').trim()
  const minValid = isValidDecimal(minValue, false)
  const minInvalid = minValue !== '' && !minValid
  const feeValid = Object.values(networkFees).every(
    (fee) => !fee.trim() || isValidDecimal(fee, true)
  )

  const save = useMutation({
    mutationFn: async () => {
      if (!rules || !minValid || !feeValid) {
        throw new Error(t('Enter valid positive withdrawal rule figures'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.withdraw.settings',
        context: { action: 'update' },
        title: t('Confirm it is you'),
        description: t(
          'Updating site withdrawal rules requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await saveAdminWithdrawRules(
        {
          expected_revision: rules.revision,
          min_usd: minValue,
          networks,
          usdt_network_fees: networkFees,
        },
        proof.proof_token
      )
      return true
    },
    onSuccess: async (saved) => {
      if (!saved) return
      toast.success(t('Saved successfully'))
      await current.refetch()
      setDraft(undefined)
    },
    onError: async (error) => {
      handleServerError(error)
      if (getServerErrorStatus(error) === 409) {
        await current.refetch()
        setDraft(undefined)
      }
    },
  })
  if (!isRoot) return null
  if (current.isError) {
    return <ErrorState onRetry={() => void current.refetch()} />
  }
  const ready = current.isSuccess && minValid && feeValid
  return (
    <>
      <SettingsSection
        title={t('Withdrawal rules')}
        description={`${t('These figures apply only to new owner withdrawal requests.')} ${t(
          'Site owner earnings withdrawals are paid in USDT (TRC20 / BEP20 / Polygon / X Layer).'
        )} ${t('Each USD after fees pays 1 USDT.')}`}
      >
        <div className='flex flex-col gap-5'>
          <div className='grid max-w-2xl gap-4 sm:grid-cols-2'>
            <div className='flex flex-col gap-2'>
              <Label htmlFor='withdraw-min'>
                {t('Minimum withdrawal (USD)')}
              </Label>
              <Input
                id='withdraw-min'
                className='sm:max-w-48'
                value={rules?.min_usd ?? ''}
                disabled={!rules || save.isPending}
                inputMode='decimal'
                aria-invalid={minInvalid}
                onChange={(event) =>
                  rules && setDraft({ ...rules, min_usd: event.target.value })
                }
              />
              {minInvalid && (
                <p className='text-destructive text-xs' role='alert'>
                  {t('Must be greater than 0')}
                </p>
              )}
            </div>
          </div>
          <USDTNetworkFeeFields
            idPrefix='site-owner-withdraw'
            networks={networks}
            disabled={!rules || save.isPending}
            fees={networkFees}
            onToggleNetwork={(network, checked) =>
              rules &&
              setDraft({
                ...rules,
                networks: checked
                  ? [...networks, network]
                  : networks.filter((item) => item !== network),
              })
            }
            onFeeChange={(network, value) =>
              rules &&
              setDraft({
                ...rules,
                usdt_network_fees: { ...networkFees, [network]: value },
              })
            }
          />
          <div>
            <Button
              type='button'
              disabled={save.isPending || !ready}
              onClick={() => save.mutate()}
            >
              {t('Save')}
            </Button>
          </div>
        </div>
      </SettingsSection>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
