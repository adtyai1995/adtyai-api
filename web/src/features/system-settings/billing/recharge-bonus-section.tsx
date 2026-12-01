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
import * as React from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { adtyTopupQueryKeys } from '@/features/wallet/adty/api'
import { PaymentMethodIcon } from '@/features/wallet/adty/components/payment-logos'
import { useAuthQuery, setAuthQueryData } from '@/hooks/use-auth-query'
import { api, securityProofConfig } from '@/lib/api'
import {
  formatBonusRateDecimalPreview,
  isValidBonusRateDecimal,
} from '@/lib/bonus-rate'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

type MainBonusMethodRule = {
  enabled: boolean
  rate: string
}

type MainBonusMethodsMap = Record<string, MainBonusMethodRule>

const MAIN_BONUS_METHODS = [{ key: 'usdt', labelKey: 'USDT' }] as const
const HIGH_BONUS_CONFIRM_THRESHOLD = 0.2

type BonusSavePayload = {
  method: string
  enabled: boolean
  rate: string
  confirm_high_bonus?: boolean
}

type PendingHighBonusConfirm = {
  method: string
  enabled: boolean
  rate: string
  percent: string
}

export function RechargeBonusSection() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [drafts, setDrafts] = React.useState<MainBonusMethodsMap>({})
  const savedRef = React.useRef<MainBonusMethodsMap | null>(null)
  const [savingMethod, setSavingMethod] = React.useState<string | null>(null)
  const [pendingHighBonus, setPendingHighBonus] =
    React.useState<PendingHighBonusConfirm | null>(null)

  const query = useAuthQuery({
    queryKey: ['adty-admin-bonus-methods'],
    queryFn: async () => {
      const res = await api.get<{
        success: boolean
        message?: string
        data?: MainBonusMethodsMap
      }>('/api/adty/admin/bonus-methods')
      return requireServerSuccess(res.data).data ?? {}
    },
  })

  React.useEffect(() => {
    if (!query.data) return
    const incoming: MainBonusMethodsMap = {}
    for (const item of MAIN_BONUS_METHODS) {
      const remote = query.data?.[item.key]
      incoming[item.key] = {
        enabled: Boolean(remote?.enabled),
        rate: remote?.rate ?? '',
      }
    }
    const prevSaved = savedRef.current
    if (!prevSaved) {
      savedRef.current = incoming
      setDrafts(incoming)
      return
    }
    setDrafts((prev) => {
      const next: MainBonusMethodsMap = { ...prev }
      for (const item of MAIN_BONUS_METHODS) {
        const cur = prev[item.key]
        const base = prevSaved[item.key]
        const isClean =
          !cur ||
          !base ||
          (cur.enabled === base.enabled && cur.rate === base.rate)
        if (isClean) {
          next[item.key] = incoming[item.key]
        }
      }
      return next
    })
    savedRef.current = incoming
  }, [query.data])

  const mutation = useMutation({
    mutationFn: async (payload: BonusSavePayload) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.bonus_method.write',
        context: { site_id: 0, action: 'main_rates' },
        title: t('Confirm it is you'),
        description: t(
          'Updating main-site recharge bonus rates requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      const res = await api.put<{
        success: boolean
        message?: string
        data?: MainBonusMethodsMap
      }>(
        '/api/adty/admin/bonus-methods',
        payload,
        securityProofConfig(proof.proof_token)
      )
      return requireServerSuccess(res.data).data ?? {}
    },
    onSuccess: (updated, variables) => {
      if (!updated) return
      const remote = updated[variables.method]
      const savedEntry = {
        enabled: Boolean(remote?.enabled),
        rate: remote?.rate ?? '',
      }
      if (savedRef.current) {
        savedRef.current = {
          ...savedRef.current,
          [variables.method]: savedEntry,
        }
      }
      setDrafts((prev) => ({
        ...prev,
        [variables.method]: savedEntry,
      }))
      setAuthQueryData(queryClient, ['adty-admin-bonus-methods'], updated)
      void queryClient.invalidateQueries({ queryKey: adtyTopupQueryKeys.info })
      toast.success(t('Saved'))
    },
    onError: (error) => handleServerError(error),
    onSettled: () => setSavingMethod(null),
  })

  const submitSave = (
    methodKey: string,
    enabled: boolean,
    rate: string,
    confirmHighBonus = false
  ) => {
    setSavingMethod(methodKey)
    const payload: BonusSavePayload = {
      method: methodKey,
      enabled,
      rate,
    }
    if (confirmHighBonus) {
      payload.confirm_high_bonus = true
    }
    mutation.mutate(payload)
  }

  const handleSave = (methodKey: string) => {
    const draft = drafts[methodKey] ?? { enabled: false, rate: '' }
    const trimmed = draft.rate.trim()
    if (draft.enabled) {
      if (!isValidBonusRateDecimal(trimmed)) {
        toast.error(t('Enter a decimal rate between 0 and 1 (e.g. 0.025)'))
        return
      }
    } else if (trimmed !== '' && !isValidBonusRateDecimal(trimmed)) {
      toast.error(t('Enter a decimal rate between 0 and 1 (e.g. 0.025)'))
      return
    }
    const normalizedRate = trimmed || '0'
    if (
      draft.enabled &&
      Number(normalizedRate) > HIGH_BONUS_CONFIRM_THRESHOLD
    ) {
      const percent = String(Number((Number(normalizedRate) * 100).toFixed(4)))
      setPendingHighBonus({
        method: methodKey,
        enabled: draft.enabled,
        rate: normalizedRate,
        percent,
      })
      return
    }
    submitSave(methodKey, draft.enabled, normalizedRate)
  }

  let bodyContent: React.ReactNode
  if (query.isPending) {
    bodyContent = (
      <div className='space-y-3 p-5 sm:p-6'>
        <Skeleton className='h-12 w-full' />
      </div>
    )
  } else if (query.isError) {
    bodyContent = (
      <div className='p-5 sm:p-6'>
        <ErrorState
          className='min-h-32'
          title={t('Failed to load')}
          onRetry={() => void query.refetch()}
        />
      </div>
    )
  } else {
    bodyContent = (
      <div className='divide-border divide-y'>
        {MAIN_BONUS_METHODS.map((item) => {
          const draft = drafts[item.key] ?? { enabled: false, rate: '' }
          const percentHint = formatBonusRateDecimalPreview(draft.rate)
          const isSavingThis = savingMethod === item.key && mutation.isPending
          return (
            <div
              key={item.key}
              className='flex flex-col gap-3 px-5 py-4 sm:flex-row sm:items-center sm:justify-between sm:px-6'
            >
              <div className='flex items-center gap-3'>
                <Switch
                  id={`main-bonus-switch-${item.key}`}
                  checked={draft.enabled}
                  onCheckedChange={(checked) =>
                    setDrafts((prev) => ({
                      ...prev,
                      [item.key]: {
                        enabled: checked,
                        rate: prev[item.key]?.rate ?? '',
                      },
                    }))
                  }
                />
                <PaymentMethodIcon
                  method={item.key}
                  className='size-6 shrink-0'
                />
                <Label
                  htmlFor={`main-bonus-switch-${item.key}`}
                  className='min-w-24 font-medium'
                >
                  {t(item.labelKey)}
                </Label>
              </div>
              <div className='flex flex-wrap items-center gap-2.5'>
                <div className='flex items-center gap-2'>
                  <Input
                    type='text'
                    inputMode='decimal'
                    aria-label={`${t(item.labelKey)} ${t('Bonus rate')}`}
                    placeholder='0.025'
                    className='w-32 font-mono text-xs tabular-nums'
                    value={draft.rate}
                    onChange={(event) =>
                      setDrafts((prev) => ({
                        ...prev,
                        [item.key]: {
                          enabled: prev[item.key]?.enabled ?? false,
                          rate: event.target.value,
                        },
                      }))
                    }
                  />
                  <span className='text-dim w-16 font-mono text-xs tabular-nums'>
                    {percentHint}
                  </span>
                </div>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={isSavingThis}
                  onClick={() => handleSave(item.key)}
                >
                  {t('Save')}
                </Button>
              </div>
            </div>
          )
        })}
      </div>
    )
  }

  return (
    <>
      <SettingsSection
        title={t('USDT Recharge Bonus')}
        description={t(
          'Configure the main-site USDT recharge bonus rate (0 to 1, e.g. 0.025 for 2.5%). Applies to all USDT networks. Bonus credits do not earn referral commissions.'
        )}
        bodyClassName='p-0 sm:p-0'
      >
        {bodyContent}
      </SettingsSection>
      <ConfirmDialog
        open={pendingHighBonus !== null}
        onOpenChange={(open) => {
          if (!open) setPendingHighBonus(null)
        }}
        title={t('Confirm high recharge bonus rate')}
        desc={t(
          'You are enabling a {{percent}}% USDT recharge bonus. Rates above 20% significantly increase platform bonus credit cost and subsidy risk. Please verify the decimal value before continuing.',
          { percent: pendingHighBonus?.percent ?? '' }
        )}
        cancelBtnText={t('Cancel')}
        confirmText={t('Confirm and save')}
        destructive
        handleConfirm={() => {
          if (!pendingHighBonus) return
          const next = pendingHighBonus
          setPendingHighBonus(null)
          submitSave(next.method, next.enabled, next.rate, true)
        }}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
