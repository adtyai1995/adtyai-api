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
import {
  canonicalWithdrawNetworks,
  USDT_NETWORKS,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'
import { useAuthStore } from '@/stores/auth-store'

import { getAdminWithdrawRules, saveAdminWithdrawRules } from '../api'

const FEE_DECIMAL_PLACES = 6

type WithdrawRules = Awaited<ReturnType<typeof getAdminWithdrawRules>>
type RuleDraft = {
  baseline: WithdrawRules
  values: WithdrawRules
  feeConflicts: UsdtNetwork[]
  minimumConflict?: boolean
}

function equalAmount(left: string, right: string): boolean {
  const units = parseUsdUnits(left)
  return left === right || (units !== null && units === parseUsdUnits(right))
}

function mergeRules(draft: RuleDraft, latest: WithdrawRules): RuleDraft {
  const { baseline, values } = draft
  const originalMinimum = baseline.min_usd ?? ''
  const draftMinimum = values.min_usd ?? ''
  const savedMinimum = latest.min_usd ?? ''
  const minimumEdited = !equalAmount(draftMinimum, originalMinimum)
  const minimumConflict =
    minimumEdited &&
    !equalAmount(savedMinimum, originalMinimum) &&
    !equalAmount(savedMinimum, draftMinimum)
  const fees = { ...latest.usdt_network_fees }
  const feeConflicts: UsdtNetwork[] = []
  for (const network of USDT_NETWORKS) {
    const original = baseline.usdt_network_fees[network]?.trim() || '0'
    const entered = values.usdt_network_fees[network]?.trim() || '0'
    const committed = latest.usdt_network_fees[network]?.trim() || '0'
    if (equalAmount(entered, original)) continue
    if (!equalAmount(committed, original) && !equalAmount(committed, entered)) {
      feeConflicts.push(network)
    }
    fees[network] = values.usdt_network_fees[network]
  }
  const originalNetworks = canonicalWithdrawNetworks(baseline.networks)
  const draftNetworks = canonicalWithdrawNetworks(values.networks)
  const savedNetworks = canonicalWithdrawNetworks(latest.networks)
  const networks = USDT_NETWORKS.filter((network) => {
    const enabled = draftNetworks.includes(network)
    return enabled !== originalNetworks.includes(network)
      ? enabled
      : savedNetworks.includes(network)
  })
  return {
    baseline: latest,
    values: {
      ...latest,
      min_usd: minimumEdited ? values.min_usd : latest.min_usd,
      networks,
      usdt_network_fees: fees,
    },
    feeConflicts,
    minimumConflict,
  }
}

function isValidDecimal(
  raw: string,
  allowZero: boolean,
  maxDecimals = 8
): boolean {
  const trimmed = raw.trim()
  if (!/^\d{1,12}(?:\.\d{1,8})?$/.test(trimmed)) return false
  const units = parseUsdUnits(trimmed, { maxDecimals })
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
  const [draft, setDraft] = useState<RuleDraft>()
  const rules = draft?.values ?? current.data
  const update = (changes: Partial<WithdrawRules>) => {
    if (!rules || !current.data) return
    setDraft(
      draft
        ? { ...draft, values: { ...rules, ...changes } }
        : {
            baseline: current.data,
            values: { ...rules, ...changes },
            feeConflicts: [],
          }
    )
  }
  const networks = canonicalWithdrawNetworks(rules?.networks)
  const networkFees = rules?.usdt_network_fees ?? {}
  const minValue = (rules?.min_usd ?? '').trim()
  const minValid = isValidDecimal(minValue, false)
  const minInvalid = minValue !== '' && !minValid
  const invalidFees = networks.filter((network) => {
    const fee = networkFees[network]?.trim()
    return fee && !isValidDecimal(fee, true, FEE_DECIMAL_PLACES)
  })
  const feeValid = invalidFees.length === 0

  const save = useMutation({
    mutationFn: async (submission: RuleDraft) => {
      if (!minValid || !feeValid) {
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
          expected_revision: submission.baseline.revision,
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
    onError: async (error, submission) => {
      handleServerError(error)
      if (getServerErrorStatus(error) === 409) {
        const latest = await current.refetch()
        if (latest.isSuccess) {
          setDraft(mergeRules(submission, latest.data))
        }
      }
    },
  })
  if (!isRoot) return null
  if (current.isError) {
    return <ErrorState onRetry={() => void current.refetch()} />
  }
  const feeConflicts = draft?.feeConflicts ?? []
  const ready =
    current.isSuccess &&
    minValid &&
    feeValid &&
    feeConflicts.length === 0 &&
    !draft?.minimumConflict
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
                disabled={!rules || save.isPending || draft?.minimumConflict}
                inputMode='decimal'
                aria-invalid={minInvalid}
                onChange={(event) => update({ min_usd: event.target.value })}
              />
              {minInvalid && (
                <p className='text-destructive text-xs' role='alert'>
                  {t('Must be greater than 0')}
                </p>
              )}
              {draft?.minimumConflict && (
                <div className='space-y-2'>
                  <p role='alert' className='text-sm'>
                    {t(
                      'The saved minimum changed to {{saved}} USD. Your draft is {{draft}} USD.',
                      {
                        saved: draft.baseline.min_usd,
                        draft: minValue,
                      }
                    )}
                  </p>
                  <div className='flex flex-wrap gap-2'>
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setDraft({ ...draft, minimumConflict: false })
                      }
                    >
                      {t('Keep my changes')}
                    </Button>
                    <Button
                      type='button'
                      size='sm'
                      variant='ghost'
                      onClick={() =>
                        setDraft({
                          ...draft,
                          values: {
                            ...draft.values,
                            min_usd: draft.baseline.min_usd,
                          },
                          minimumConflict: false,
                        })
                      }
                    >
                      {t('Discard changes')}
                    </Button>
                  </div>
                </div>
              )}
            </div>
          </div>
          <USDTNetworkFeeFields
            idPrefix='site-owner-withdraw'
            networks={networks}
            disabled={!rules || save.isPending}
            fees={networkFees}
            feeDecimalPlaces={FEE_DECIMAL_PLACES}
            invalidFees={invalidFees}
            onToggleNetwork={(network, checked) => {
              const nextNetworks = checked
                ? [...networks, network]
                : networks.filter((item) => item !== network)
              if (!checked) {
                const rawFee = networkFees[network]?.trim()
                const baselineFee = (draft?.baseline ?? current.data)
                  ?.usdt_network_fees[network]
                if (
                  rawFee &&
                  !isValidDecimal(rawFee, true, FEE_DECIMAL_PLACES) &&
                  !equalAmount(rawFee, baselineFee?.trim() || '0')
                ) {
                  const nextFees = { ...networkFees }
                  if (baselineFee === undefined) delete nextFees[network]
                  else nextFees[network] = baselineFee
                  update({
                    networks: nextNetworks,
                    usdt_network_fees: nextFees,
                  })
                  return
                }
              }
              update({ networks: nextNetworks })
            }}
            onFeeChange={(network, value) =>
              update({
                usdt_network_fees: { ...networkFees, [network]: value },
              })
            }
          />
          {draft &&
            feeConflicts.map((network) => (
              <div key={network} className='space-y-2'>
                <p role='alert' className='text-sm'>
                  {t(
                    'The saved {{network}} fee changed to {{saved}} USDT. Your draft is {{draft}} USDT.',
                    {
                      network: usdtNetworkLabel(network),
                      saved: draft.baseline.usdt_network_fees[network] || '0',
                      draft: networkFees[network] || '0',
                    }
                  )}
                </p>
                <div className='flex gap-2'>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    onClick={() =>
                      setDraft({
                        ...draft,
                        feeConflicts: feeConflicts.filter(
                          (item) => item !== network
                        ),
                      })
                    }
                  >
                    {t('Use my fee')}
                  </Button>
                  <Button
                    type='button'
                    size='sm'
                    variant='ghost'
                    onClick={() => {
                      const fees = { ...networkFees }
                      const savedFee = draft.baseline.usdt_network_fees[network]
                      if (savedFee === undefined) delete fees[network]
                      else fees[network] = savedFee
                      setDraft({
                        ...draft,
                        values: { ...draft.values, usdt_network_fees: fees },
                        feeConflicts: feeConflicts.filter(
                          (item) => item !== network
                        ),
                      })
                    }}
                  >
                    {t('Keep saved fee')}
                  </Button>
                </div>
              </div>
            ))}
          {!feeValid && (
            <p className='text-destructive text-xs' role='alert'>
              {t(
                'Enter a non-negative network fee with up to 6 decimal places.'
              )}
            </p>
          )}
          <div>
            <Button
              type='button'
              disabled={save.isPending || !ready}
              onClick={() => {
                if (ready && rules) {
                  save.mutate(
                    draft ?? {
                      baseline: rules,
                      values: rules,
                      feeConflicts: [],
                    }
                  )
                }
              }}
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
