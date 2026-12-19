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

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { referralQueryKeys } from '@/features/referral/api'
import {
  ReferralRuleFieldsGrid,
  ReferralWithdrawMethodsFields,
} from '@/features/referral/shared/referral-policy-fields'
import { useAuthQuery, setAuthQueryData } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { adtySiteQueryKey } from '@/lib/adty-site'
import { getSelf } from '@/lib/api'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { parseUsdUnits } from '@/lib/money-bigint'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { usdtNetworkLabel, type UsdtNetwork } from '@/lib/withdrawal-shared'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import {
  adminReferralKeys,
  getReferralSettings,
  saveReferralSettings,
  type ReferralSettings,
  type ReferralSettingsUpdate,
} from '../api'
import {
  canonicalWithdrawMethods,
  canonicalWithdrawNetworks,
  changedNetworkFees,
  DEFAULT_FREEZE_DAYS,
  isValidRuleDraft,
  MONEY_KEYS,
  RULE_KEYS,
  RULE_MAX,
  RULE_MIN,
  toDrafts,
  type CashWithdrawMethod,
  type Drafts,
  type MoneyKey,
  type RuleKey,
} from '../lib/settings'

const FEE_DECIMAL_PLACES = 6

type NetworkFeeEdits = Record<
  string,
  { original: string; value: string; needsReview?: boolean }
>

function isValidNetworkFee(
  raw: string,
  maxDecimals: number = FEE_DECIMAL_PLACES
): boolean {
  const value = raw.trim()
  if (!value) return true
  if (/^[+-]?\d{13}/.test(value)) return false
  const units = parseUsdUnits(value, { maxDecimals })
  return units !== null && units >= 0n
}

function reconcileNetworkFeeEdits(
  edits: NetworkFeeEdits,
  saved: Record<string, string> = {}
): NetworkFeeEdits {
  const remaining: NetworkFeeEdits = {}
  for (const [network, edit] of Object.entries(edits)) {
    const committed = parseUsdUnits(saved[network] || '0')
    if (parseUsdUnits(edit.value || '0') === committed) continue
    remaining[network] = {
      ...edit,
      needsReview: parseUsdUnits(edit.original || '0') !== committed,
    }
  }
  return remaining
}

function buildReferralSettingsUpdate(
  saved: ReferralSettings,
  drafts: Drafts,
  enabled: boolean,
  withdrawMethods: CashWithdrawMethod[],
  withdrawUsdtNetworks: UsdtNetwork[],
  feeEdits: NetworkFeeEdits
): ReferralSettingsUpdate {
  const body: ReferralSettingsUpdate = {}
  const clear: NonNullable<ReferralSettingsUpdate['clear']> = []
  let withdrawalTouched = false
  for (const key of MONEY_KEYS) {
    const draft = drafts[key].trim()
    if (draft === '') {
      if (saved[key] !== null && saved[key] !== undefined) {
        clear.push(key)
        if (key !== 'default_rate') withdrawalTouched = true
      }
    } else if (Number(draft) !== saved[key]) {
      body[key] = Number(draft)
      if (key !== 'default_rate') withdrawalTouched = true
    }
  }
  for (const key of RULE_KEYS) {
    const draftValue = Number(drafts[key].trim())
    const savedValue =
      key === 'freeze_days'
        ? Math.max(saved.freeze_days ?? DEFAULT_FREEZE_DAYS, 0)
        : saved[key]
    if (draftValue !== savedValue) body[key] = draftValue
  }
  const cnyDraft = drafts.cny_rate.trim()
  if (cnyDraft !== saved.withdraw_cny_rate) {
    withdrawalTouched = true
    if (cnyDraft === '') {
      clear.push('withdraw_cny_rate')
    } else {
      body.withdraw_cny_rate = cnyDraft
    }
  }
  if (clear.length > 0) body.clear = clear
  if (enabled !== saved.enabled) body.enabled = enabled
  if (Object.keys(feeEdits).length > 0) {
    const edits = Object.entries(feeEdits)
    body.usdt_network_fee_changes = Object.fromEntries(
      edits.map(([network, edit]) => [network, edit.value])
    )
    body.expected_usdt_network_fees = Object.fromEntries(
      edits.map(([network, edit]) => [network, edit.original])
    )
  }
  const savedMethods = canonicalWithdrawMethods(saved.withdraw_methods)
  const savedNetworks = canonicalWithdrawNetworks(saved.withdraw_usdt_networks)
  const methodsChanged =
    JSON.stringify(withdrawMethods) !== JSON.stringify(savedMethods)
  const networksChanged =
    JSON.stringify(withdrawUsdtNetworks) !== JSON.stringify(savedNetworks)
  if (methodsChanged || networksChanged || withdrawalTouched) {
    body.withdraw_methods = withdrawMethods
    body.withdraw_usdt_networks = withdrawUsdtNetworks
  }
  return body
}

export function SettingsPanel(props: { canWrite: boolean }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const query = useAuthQuery({
    queryKey: adminReferralKeys.settings,
    queryFn: getReferralSettings,
  })
  const [drafts, setDrafts] = useState<Drafts | null>(null)
  const [enabled, setEnabled] = useState(false)
  const [withdrawMethods, setWithdrawMethods] = useState<CashWithdrawMethod[]>(
    []
  )
  const [withdrawUsdtNetworks, setWithdrawUsdtNetworks] = useState<
    UsdtNetwork[]
  >([])
  const saved = query.data
  const [feeEdits, setFeeEdits] = useState<NetworkFeeEdits>({})
  const feeConflicts = Object.entries(feeEdits).filter(
    ([, edit]) => edit.needsReview
  )
  const fees = {
    ...saved?.usdt_network_fees,
    ...Object.fromEntries(
      Object.entries(feeEdits)
        .filter(([, edit]) => !edit.needsReview)
        .map(([network, edit]) => [network, edit.value])
    ),
  }
  function editFees(next: Record<string, string>) {
    const edits = { ...feeEdits }
    for (const [network, value] of Object.entries(
      changedNetworkFees(next, fees)
    )) {
      const committed = saved?.usdt_network_fees?.[network] ?? ''
      if (value === committed) {
        delete edits[network]
      } else {
        edits[network] = {
          original: edits[network]?.needsReview
            ? committed
            : (edits[network]?.original ?? committed),
          value,
        }
      }
    }
    setFeeEdits(edits)
  }
  function resolveFeeConflict(network: string, useDraft: boolean) {
    const edits = { ...feeEdits }
    if (useDraft) {
      edits[network] = {
        value: edits[network].value,
        original: saved?.usdt_network_fees?.[network] ?? '',
      }
    } else {
      delete edits[network]
    }
    setFeeEdits(edits)
  }
  const previousSaved = useRef<ReferralSettings | null>(null)

  useEffect(() => {
    if (!saved) return
    const prev = previousSaved.current
    if (!prev) {
      setDrafts(toDrafts(saved))
      setEnabled(saved.enabled)
      setWithdrawMethods(canonicalWithdrawMethods(saved.withdraw_methods))
      setWithdrawUsdtNetworks(
        canonicalWithdrawNetworks(saved.withdraw_usdt_networks)
      )
      previousSaved.current = saved
      return
    }
    if (prev === saved) return
    const prevDrafts = toDrafts(prev)
    const nextDrafts = toDrafts(saved)
    setDrafts((current) => {
      if (!current) return nextDrafts
      const merged = { ...current }
      for (const key of Object.keys(nextDrafts) as Array<keyof Drafts>) {
        if (current[key] === prevDrafts[key]) {
          merged[key] = nextDrafts[key]
        }
      }
      return merged
    })
    setEnabled((current) =>
      current === prev.enabled ? saved.enabled : current
    )
    const prevMethodsJSON = JSON.stringify(
      canonicalWithdrawMethods(prev.withdraw_methods)
    )
    const nextMethods = canonicalWithdrawMethods(saved.withdraw_methods)
    setWithdrawMethods((current) =>
      JSON.stringify(current) === prevMethodsJSON ? nextMethods : current
    )
    const prevNetworksJSON = JSON.stringify(
      canonicalWithdrawNetworks(prev.withdraw_usdt_networks)
    )
    const nextNetworks = canonicalWithdrawNetworks(saved.withdraw_usdt_networks)
    setWithdrawUsdtNetworks((current) =>
      JSON.stringify(current) === prevNetworksJSON ? nextNetworks : current
    )
    previousSaved.current = saved
  }, [saved])

  const save = useMutation({
    mutationFn: async (body: ReferralSettingsUpdate) => {
      if (
        !props.canWrite ||
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.REFERRAL_SETTINGS
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.referral.admin.write',
        context: { action: 'settings.update' },
        title: t('Confirm it is you'),
        description: t(
          'Saving referral settings requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return saveReferralSettings(body, proof.proof_token)
    },
    onSuccess: (next) => {
      if (!next) return
      previousSaved.current = next
      setFeeEdits({})
      setDrafts(toDrafts(next))
      setEnabled(next.enabled)
      setWithdrawMethods(canonicalWithdrawMethods(next.withdraw_methods))
      setWithdrawUsdtNetworks(
        canonicalWithdrawNetworks(next.withdraw_usdt_networks)
      )
      setAuthQueryData(queryClient, adminReferralKeys.settings, next)
      void queryClient.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
      void queryClient.invalidateQueries({ queryKey: adtySiteQueryKey })
      void queryClient.invalidateQueries({ queryKey: referralQueryKeys.all })
      void queryClient.invalidateQueries({ queryKey: ['user', 'self'] })
      void invalidateSidebarBadges(queryClient)
      void getSelf()
        .then((res) => {
          if (res?.success && res.data) {
            useAuthStore.getState().auth.setUser(res.data as AuthUser)
          }
        })
        .catch(() => {})
      toast.success(t('Saved successfully'))
    },
    onError: async (err) => {
      handleServerError(err)
      if (getServerErrorStatus(err) === 409) {
        const latest = await query.refetch()
        if (latest.isSuccess) {
          setFeeEdits((edits) =>
            reconcileNetworkFeeEdits(edits, latest.data.usdt_network_fees)
          )
        }
      }
    },
  })

  const savedMethods = saved
    ? canonicalWithdrawMethods(saved.withdraw_methods)
    : []
  const savedNetworks = saved
    ? canonicalWithdrawNetworks(saved.withdraw_usdt_networks)
    : []
  useDraftNavigation(
    !!saved &&
      !!drafts &&
      (enabled !== saved.enabled ||
        Object.keys(feeEdits).length > 0 ||
        JSON.stringify(drafts) !== JSON.stringify(toDrafts(saved)) ||
        JSON.stringify(withdrawMethods) !== JSON.stringify(savedMethods) ||
        JSON.stringify(withdrawUsdtNetworks) !== JSON.stringify(savedNetworks))
  )
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  if (!saved || !drafts) return <LoadingState />
  const disabled = !props.canWrite || save.isPending || verification.isActive

  const labels: Record<MoneyKey | RuleKey, string> = {
    default_rate: t('Default commission rate (%)'),
    min_withdraw_usd: t('Minimum withdrawal (USD)'),
    cookie_ttl_days: t('Referral cookie (days)'),
    freeze_days: t('Freeze period (days)'),
    cancel_window_minutes: t('Cancel window (minutes)'),
    self_invite_window_days: t('Self-invite check window (days)'),
    batch_register_threshold: t(
      'Sign-ups from one IP before freezing (0 = off)'
    ),
    batch_register_window_hours: t('Batch sign-up window (hours)'),
  }
  const set = (key: keyof Drafts, value: string) =>
    setDrafts((prev) => (prev ? { ...prev, [key]: value } : prev))
  const rateMissing = drafts.default_rate.trim() === ''
  const usdtEnabled = withdrawMethods.includes('usdt')
  const alipayEnabled = withdrawMethods.includes('alipay')
  const anyCashEnabled = usdtEnabled || alipayEnabled
  const usdtChainError =
    usdtEnabled && withdrawUsdtNetworks.length === 0
      ? t('Choose at least one chain')
      : ''
  const minRaw = drafts.min_withdraw_usd.trim()
  const minVal = Number(minRaw)
  let minMissingError = ''
  if (anyCashEnabled && minRaw === '') {
    minMissingError = t('Not set')
  } else if (
    (anyCashEnabled || minRaw !== '') &&
    (!Number.isFinite(minVal) || !(minVal > 0))
  ) {
    minMissingError = t('Must be greater than 0')
  }

  const invalidFeeNetworks = usdtEnabled
    ? withdrawUsdtNetworks.filter((network) => {
        const rawFee = fees[network] ?? ''
        const committedFee = saved.usdt_network_fees?.[network] ?? ''
        const isUnmodifiedLegacy =
          !Object.hasOwn(feeEdits, network) && rawFee === committedFee
        return !isValidNetworkFee(
          rawFee,
          isUnmodifiedLegacy ? 8 : FEE_DECIMAL_PLACES
        )
      })
    : []
  const cnyRateNum = Number(drafts.cny_rate)
  const cnyRateMissingError =
    alipayEnabled &&
    (drafts.cny_rate.trim() === '' ||
      !Number.isFinite(cnyRateNum) ||
      !(cnyRateNum > 0))
      ? t('Not set')
      : ''
  const ruleErrors: Partial<Record<RuleKey, string>> = {}
  for (const key of RULE_KEYS) {
    if (!isValidRuleDraft(key, drafts[key])) {
      ruleErrors[key] =
        key === 'freeze_days'
          ? t('Freeze days must be between 0 and 90')
          : t('Invalid parameters')
    }
  }
  const hasRuleValidationError = Object.keys(ruleErrors).length > 0
  const hasValidationError = Boolean(
    usdtChainError ||
    minMissingError ||
    invalidFeeNetworks.length ||
    feeConflicts.length ||
    cnyRateMissingError ||
    hasRuleValidationError
  )

  const toggleMethod = (method: CashWithdrawMethod, checked: boolean) => {
    if (method === 'usdt' && !checked) {
      setFeeEdits((prev) => {
        let changed = false
        const updated = { ...prev }
        for (const [network, edit] of Object.entries(updated)) {
          if (!isValidNetworkFee(edit.value)) {
            delete updated[network]
            changed = true
          }
        }
        return changed ? updated : prev
      })
    }
    setWithdrawMethods((prev) => {
      const next = checked
        ? [...prev, method]
        : prev.filter((item) => item !== method)
      return canonicalWithdrawMethods(next)
    })
  }

  const handleNetworksChange = (next: UsdtNetwork[]) => {
    const removed = withdrawUsdtNetworks.filter(
      (network) => !next.includes(network)
    )
    if (removed.length > 0) {
      setFeeEdits((prev) => {
        let changed = false
        const updated = { ...prev }
        for (const network of removed) {
          const edit = updated[network]
          if (edit && !isValidNetworkFee(edit.value)) {
            delete updated[network]
            changed = true
          }
        }
        return changed ? updated : prev
      })
    }
    setWithdrawUsdtNetworks(next)
  }

  return (
    <>
      <form
        className='flex flex-col gap-6'
        onSubmit={(event) => {
          event.preventDefault()
          if (disabled || hasValidationError) return
          save.mutate(
            buildReferralSettingsUpdate(
              saved,
              drafts,
              enabled,
              withdrawMethods,
              withdrawUsdtNetworks,
              feeEdits
            )
          )
        }}
      >
        <SettingsSection
          title={t('Referral program')}
          description={t(
            'Commissions are calculated on actual paid-principal consumption using the live rate and settled hourly on the hour.'
          )}
        >
          <div className='flex max-w-xl items-center justify-between gap-4'>
            <div className='flex flex-col gap-0.5'>
              <Label htmlFor='referral-enabled'>{t('Referral program')}</Label>
              {rateMissing && (
                <span className='text-dim text-[12.5px]'>
                  {t('Set the default rate first')}
                </span>
              )}
            </div>
            <Switch
              id='referral-enabled'
              checked={enabled}
              disabled={disabled || (rateMissing && !enabled)}
              onCheckedChange={setEnabled}
            />
          </div>
        </SettingsSection>

        <SettingsSection title={t('Money (no built-in values)')}>
          <div className='grid max-w-md gap-4 sm:grid-cols-2'>
            <div className='space-y-2'>
              <Label htmlFor='referral-default_rate'>
                {labels.default_rate}
              </Label>
              <Input
                id='referral-default_rate'
                className='sm:max-w-44'
                disabled={disabled}
                type='number'
                min={0}
                step='0.01'
                value={drafts.default_rate}
                placeholder={t('Not set')}
                onChange={(event) => set('default_rate', event.target.value)}
              />
              {rateMissing ? (
                <p className='text-warning text-xs'>{t('Not set')}</p>
              ) : (
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Live rate applied to future hourly paid-principal consumption settlements.'
                  )}
                </p>
              )}
            </div>
            <div className='space-y-2'>
              <Label htmlFor='referral-min_withdraw_usd'>
                {labels.min_withdraw_usd}
              </Label>
              <Input
                id='referral-min_withdraw_usd'
                className='sm:max-w-44'
                disabled={disabled}
                type='number'
                min={0}
                step='0.01'
                value={drafts.min_withdraw_usd}
                placeholder={t('Not set')}
                aria-invalid={Boolean(minMissingError)}
                onChange={(event) =>
                  set('min_withdraw_usd', event.target.value)
                }
              />
              {minMissingError ? (
                <p className='text-destructive text-xs'>{minMissingError}</p>
              ) : (
                drafts.min_withdraw_usd.trim() === '' && (
                  <p className='text-warning text-xs'>{t('Not set')}</p>
                )
              )}
            </div>
          </div>
        </SettingsSection>

        <SettingsSection
          title={t('Cash withdrawal methods')}
          description={t('Transfer to account balance is always enabled.')}
        >
          <div className='flex max-w-2xl flex-col gap-5'>
            <ReferralWithdrawMethodsFields
              idPrefix='referral'
              disabled={disabled}
              methods={withdrawMethods}
              networks={withdrawUsdtNetworks}
              fees={fees}
              feeDecimalPlaces={FEE_DECIMAL_PLACES}
              invalidFees={invalidFeeNetworks}
              cnyRate={drafts.cny_rate}
              usdtChainError={usdtChainError}
              cnyRateMissingError={cnyRateMissingError}
              cnyRateHint={
                <p className='text-dim text-xs' data-testid='cny-updated'>
                  {saved.withdraw_cny_rate_updated_at > 0
                    ? t('Updated {{time}}', {
                        time: formatTimestamp(
                          saved.withdraw_cny_rate_updated_at
                        ),
                      })
                    : t('Not set')}
                </p>
              }
              onToggleMethod={toggleMethod}
              onNetworksChange={handleNetworksChange}
              onFeesChange={editFees}
              onCnyRateChange={(value) => set('cny_rate', value)}
            />
            {invalidFeeNetworks.map((network) => (
              <p
                key={network}
                role='alert'
                className='text-destructive text-xs'
              >
                {usdtNetworkLabel(network)} ·{' '}
                {t(
                  'Enter a nonnegative fee in plain decimal notation, with up to 12 whole digits and 6 decimal places.'
                )}
              </p>
            ))}
            {feeConflicts.map(([network, edit]) => (
              <div key={network} className='space-y-2'>
                <p role='alert' className='text-sm'>
                  {t(
                    'The saved {{network}} fee changed to {{saved}} USDT. Your draft is {{draft}} USDT.',
                    {
                      network: usdtNetworkLabel(network),
                      saved: saved.usdt_network_fees?.[network] || '0',
                      draft: edit.value || '0',
                    }
                  )}
                </p>
                <div className='flex gap-2'>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={disabled}
                    onClick={() => resolveFeeConflict(network, true)}
                  >
                    {t('Use my fee')}
                  </Button>
                  <Button
                    type='button'
                    size='sm'
                    variant='ghost'
                    disabled={disabled}
                    onClick={() => resolveFeeConflict(network, false)}
                  >
                    {t('Keep saved fee')}
                  </Button>
                </div>
              </div>
            ))}
          </div>
        </SettingsSection>

        <SettingsSection title={t('Rules')}>
          <div className='grid max-w-3xl gap-4 sm:grid-cols-2 lg:grid-cols-3'>
            <ReferralRuleFieldsGrid
              idPrefix='referral'
              disabled={disabled}
              inputClassName='sm:max-w-44'
              items={RULE_KEYS.map((key) => ({
                key,
                label: labels[key],
                value: drafts[key],
                min: RULE_MIN[key],
                max: RULE_MAX[key],
                error: ruleErrors[key],
                hint:
                  key === 'freeze_days'
                    ? t(
                        '0–90 days (default 7). 0 credits withdrawable balance right after hourly settlement; >0 freezes for that many days before auto-releasing.'
                      )
                    : undefined,
              }))}
              onChange={(key, value) => set(key as RuleKey, value)}
            />
          </div>
        </SettingsSection>

        <div>
          <Button
            variant='brand'
            type='submit'
            disabled={disabled || hasValidationError}
          >
            {t('Save Changes')}
          </Button>
        </div>
      </form>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
