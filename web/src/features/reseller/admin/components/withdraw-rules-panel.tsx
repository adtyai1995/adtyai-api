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
import { useAuthStore } from '@/stores/auth-store'

import { getAdminWithdrawRules, saveAdminWithdrawRules } from '../api'

const USDT_RATE_MIN_UNITS = 95_000_000n
const USDT_RATE_MAX_UNITS = 105_000_000n

function isValidDecimal(raw: string, allowZero: boolean): boolean {
  const trimmed = raw.trim()
  if (!/^\d+(?:\.\d{1,8})?$/.test(trimmed)) return false
  const units = parseUsdUnits(trimmed)
  if (units === null) return false
  return allowZero ? units >= 0n : units > 0n
}

function isValidUsdtRate(raw: string): boolean {
  const trimmed = raw.trim()
  if (!/^\d+(?:\.\d{1,8})?$/.test(trimmed)) return false
  const units = parseUsdUnits(trimmed)
  if (units === null) return false
  return units >= USDT_RATE_MIN_UNITS && units <= USDT_RATE_MAX_UNITS
}

/** Root enters every withdrawal figure. The form does not suggest a minimum, fee, or rate. */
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
  const [minUsd, setMinUsd] = useState<string>()
  const [feeUsd, setFeeUsd] = useState<string>()
  const [usdtRate, setUsdtRate] = useState<string>()

  const minValue = (minUsd ?? current.data?.min_usd ?? '').trim()
  const feeValue = (feeUsd ?? current.data?.fee_usd ?? '').trim()
  const rateValue = (usdtRate ?? current.data?.usdt_usd_rate ?? '').trim()

  const minValid = isValidDecimal(minValue, false)
  const feeValid = isValidDecimal(feeValue, true)
  const rateValid = isValidUsdtRate(rateValue)
  const minUnits = minValid ? parseUsdUnits(minValue) : null
  const feeUnits = feeValid ? parseUsdUnits(feeValue) : null
  const feeNotLessThanMin =
    minUnits !== null && feeUnits !== null && feeUnits >= minUnits
  const minInvalid = minValue !== '' && !minValid
  const feeInvalid = (feeValue !== '' && !feeValid) || feeNotLessThanMin
  const rateInvalid = rateValue !== '' && !rateValid

  const save = useMutation({
    mutationFn: async () => {
      if (!rateValid) {
        throw new Error(t('USDT/USD rate must be between 0.95 and 1.05'))
      }
      if (!minValid || !feeValid) {
        throw new Error(t('Enter valid positive withdrawal rule figures'))
      }
      if (feeNotLessThanMin) {
        throw new Error(t('Fee must be less than minimum withdrawal'))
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
          min_usd: minValue,
          fee_usd: feeValue,
          usdt_usd_rate: rateValue,
        },
        proof.proof_token
      )
      return true
    },
    onSuccess: async (saved) => {
      if (!saved) return
      toast.success(t('Saved successfully'))
      await current.refetch()
      setMinUsd(undefined)
      setFeeUsd(undefined)
      setUsdtRate(undefined)
    },
    onError: (error) => handleServerError(error),
  })
  if (!isRoot) return null
  if (current.isError) {
    return <ErrorState onRetry={() => void current.refetch()} />
  }
  const ready =
    current.isSuccess && minValid && feeValid && !feeNotLessThanMin && rateValid
  return (
    <>
      <SettingsSection
        title={t('Withdrawal rules')}
        description={`${t('These figures apply only to new owner withdrawal requests.')} ${t(
          'Site owner earnings withdrawals are paid in USDT (TRC20 / BEP20 / Polygon / X Layer).'
        )}`}
      >
        <div className='flex flex-col gap-5'>
          <div className='grid max-w-2xl gap-4 sm:grid-cols-3'>
            <div className='flex flex-col gap-2'>
              <Label htmlFor='withdraw-min'>
                {t('Minimum withdrawal (USD)')}
              </Label>
              <Input
                id='withdraw-min'
                className='sm:max-w-48'
                value={minUsd ?? current.data?.min_usd ?? ''}
                inputMode='decimal'
                aria-invalid={minInvalid}
                onChange={(event) => setMinUsd(event.target.value)}
              />
              {minInvalid && (
                <p className='text-destructive text-xs' role='alert'>
                  {t('Must be greater than 0')}
                </p>
              )}
            </div>
            <div className='flex flex-col gap-2'>
              <Label htmlFor='withdraw-fee'>{t('Fee (USD)')}</Label>
              <Input
                id='withdraw-fee'
                className='sm:max-w-48'
                value={feeUsd ?? current.data?.fee_usd ?? ''}
                inputMode='decimal'
                aria-invalid={feeInvalid}
                onChange={(event) => setFeeUsd(event.target.value)}
              />
              {feeInvalid && (
                <p className='text-destructive text-xs' role='alert'>
                  {feeNotLessThanMin
                    ? t('Fee must be less than minimum withdrawal')
                    : t('Must be 0 or greater')}
                </p>
              )}
            </div>
            <div className='flex flex-col gap-2'>
              <Label htmlFor='withdraw-usdt'>{t('USDT/USD rate')}</Label>
              <Input
                id='withdraw-usdt'
                className='sm:max-w-48'
                value={usdtRate ?? current.data?.usdt_usd_rate ?? ''}
                inputMode='decimal'
                aria-invalid={rateInvalid}
                onChange={(event) => setUsdtRate(event.target.value)}
              />
              {rateInvalid && (
                <p className='text-destructive text-xs' role='alert'>
                  {t('Must be between 0.95 and 1.05')}
                </p>
              )}
            </div>
          </div>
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
