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
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { siteOwnerKeys } from '@/lib/adty-query-keys'
import { adtySiteQueryKey } from '@/lib/adty-site'
import { getSelf } from '@/lib/api'
import { formatShanghaiUnix } from '@/lib/dayjs'
import { handleServerError } from '@/lib/handle-server-error'
import {
  formatUsdUnits,
  isPositiveDecimalUsd,
  parseUsdUnits,
} from '@/lib/money-bigint'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import {
  USDT_NETWORKS,
  canonicalWithdrawMethods,
  canonicalWithdrawNetworks,
  usdtNetworkLabel,
  type CashWithdrawMethod,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import {
  getOwnerSiteReferral,
  resumeOwnerSiteReferral,
  saveOwnerSiteReferral,
  type SiteMarketingUpdate,
  type SiteReferralView,
} from './api'
import {
  decimalRateToPercentString,
  DEFAULT_SITE_OBSERVATION_DAYS,
  isValidSiteObservationDays,
  MAX_SITE_OBSERVATION_DAYS,
  MAX_SITE_REFERRAL_RATE_PERCENT,
  percentStringToDecimalRate,
  validSiteReferralRatePercent,
} from './site-referral-helpers'

type SiteRuleKey =
  | 'cookie_ttl_days'
  | 'observation_days'
  | 'cancel_window_minutes'
  | 'self_invite_window_days'
  | 'batch_register_threshold'
  | 'batch_register_window_hours'

const SITE_RULE_KEYS: SiteRuleKey[] = [
  'cookie_ttl_days',
  'observation_days',
  'cancel_window_minutes',
  'self_invite_window_days',
  'batch_register_threshold',
  'batch_register_window_hours',
]

type SiteSettingsDraft = Record<UsdtNetwork, string> & {
  rate_percent: string
  min_usd: string
  cny_rate: string
  cookie_ttl_days: string
  observation_days: string
  cancel_window_minutes: string
  self_invite_window_days: string
  batch_register_threshold: string
  batch_register_window_hours: string
}

const FEE_DECIMAL_PLACES = 6

type SiteFeeDrafts = Partial<Record<UsdtNetwork, string>>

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

function equalNetworkFee(left: string, right: string): boolean {
  const leftUnits = parseUsdUnits(left.trim() || '0')
  const rightUnits = parseUsdUnits(right.trim() || '0')
  return left === right || (leftUnits !== null && leftUnits === rightUnits)
}

function formatFundingAmount(amount: string | undefined): string {
  const units = parseUsdUnits(amount)
  return units === null
    ? '—'
    : `$${formatUsdUnits(units, { minFractionDigits: 2 })}`
}

function toDraft(policy: SiteReferralView): SiteSettingsDraft {
  return {
    rate_percent: policy.rate_configured
      ? decimalRateToPercentString(policy.rate)
      : '',
    min_usd: String(policy.min_usd ?? ''),
    TRC20: policy.usdt_network_fees?.TRC20 ?? '',
    BEP20: policy.usdt_network_fees?.BEP20 ?? '',
    POLYGON: policy.usdt_network_fees?.POLYGON ?? '',
    XLAYER: policy.usdt_network_fees?.XLAYER ?? '',
    cny_rate: String(policy.cny_rate ?? ''),
    cookie_ttl_days:
      policy.cookie_ttl_days === null || policy.cookie_ttl_days === undefined
        ? ''
        : String(policy.cookie_ttl_days),
    observation_days:
      policy.observation_days === null || policy.observation_days === undefined
        ? String(DEFAULT_SITE_OBSERVATION_DAYS)
        : String(Math.max(policy.observation_days, 0)),
    cancel_window_minutes:
      policy.cancel_window_minutes === null ||
      policy.cancel_window_minutes === undefined
        ? ''
        : String(policy.cancel_window_minutes),
    self_invite_window_days:
      policy.self_invite_window_days === null ||
      policy.self_invite_window_days === undefined
        ? ''
        : String(policy.self_invite_window_days),
    batch_register_threshold:
      policy.batch_register_threshold === null ||
      policy.batch_register_threshold === undefined
        ? ''
        : String(policy.batch_register_threshold),
    batch_register_window_hours:
      policy.batch_register_window_hours === null ||
      policy.batch_register_window_hours === undefined
        ? ''
        : String(policy.batch_register_window_hours),
  }
}

function buildSiteReferralUpdate(
  saved: SiteReferralView,
  draft: SiteSettingsDraft,
  enabled: boolean,
  methods: CashWithdrawMethod[],
  networks: UsdtNetwork[]
): SiteMarketingUpdate {
  const baseline = toDraft(saved)
  const payload: SiteMarketingUpdate = {}
  const savedMethods = canonicalWithdrawMethods(saved.withdraw_methods)
  const savedNetworks = canonicalWithdrawNetworks(saved.withdraw_usdt_networks)

  if (enabled !== Boolean(saved.enabled)) {
    payload.enabled = enabled
  }
  if (draft.rate_percent.trim() !== baseline.rate_percent.trim()) {
    if (draft.rate_percent.trim() !== '') {
      payload.rate = percentStringToDecimalRate(draft.rate_percent)
    }
  }
  let withdrawalTouched = false
  if (draft.min_usd.trim() !== baseline.min_usd.trim()) {
    payload.min_usd = draft.min_usd.trim()
    withdrawalTouched = true
  }
  if (USDT_NETWORKS.some((network) => draft[network] !== baseline[network])) {
    payload.usdt_network_fees = Object.fromEntries(
      USDT_NETWORKS.map((network) => [network, draft[network].trim()])
    )
    withdrawalTouched = true
  }
  if (draft.cny_rate.trim() !== baseline.cny_rate.trim()) {
    payload.cny_rate = draft.cny_rate.trim()
    withdrawalTouched = true
  }
  const methodsChanged =
    JSON.stringify(methods) !== JSON.stringify(savedMethods)
  const networksChanged =
    JSON.stringify(networks) !== JSON.stringify(savedNetworks)
  if (methodsChanged || networksChanged || withdrawalTouched) {
    payload.withdraw_methods = methods
    payload.withdraw_usdt_networks = networks
  }

  for (const key of SITE_RULE_KEYS) {
    if (draft[key].trim() !== baseline[key].trim()) {
      payload[key] = draft[key].trim()
    }
  }

  return payload
}

/** Unified subsite referral settings matching main-site SettingsPanel (R-37 #1). */
export function SiteReferralPanel(props: {
  siteId?: number
  closing?: boolean
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const query = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral', {}),
    queryFn: getOwnerSiteReferral,
  })
  const saved = query.data

  const [draft, setDraft] = useState<SiteSettingsDraft | null>(null)
  const [enabled, setEnabled] = useState(false)
  const [methods, setMethods] = useState<CashWithdrawMethod[]>([])
  const [networks, setNetworks] = useState<UsdtNetwork[]>([])
  const [feeConflicts, setFeeConflicts] = useState<UsdtNetwork[]>([])
  const feeBaselines = useRef<SiteFeeDrafts>({})
  const draftRevision = useRef<number | undefined>(undefined)
  const rememberRevision = () => {
    draftRevision.current ??= saved?.revision
  }
  const previousSaved = useRef<SiteReferralView | null>(null)
  const resetOnNextSaved = useRef(false)

  function resetDraft(next: SiteReferralView) {
    setDraft(toDraft(next))
    setEnabled(next.enabled === true)
    setMethods(canonicalWithdrawMethods(next.withdraw_methods))
    setNetworks(canonicalWithdrawNetworks(next.withdraw_usdt_networks))
    setFeeConflicts([])
    feeBaselines.current = {}
    resetOnNextSaved.current = false
    draftRevision.current = undefined
    previousSaved.current = next
  }

  useEffect(() => {
    if (!saved) return
    const prev = previousSaved.current
    if (!prev || resetOnNextSaved.current) {
      resetDraft(saved)
      return
    }
    if (prev === saved) return
    const prevDraft = toDraft(prev)
    const nextDraft = toDraft(saved)
    setDraft((current) => {
      if (!current) return nextDraft
      const merged = { ...current }
      for (const key of Object.keys(nextDraft) as Array<
        keyof SiteSettingsDraft
      >) {
        if (current[key] === prevDraft[key]) {
          merged[key] = nextDraft[key]
        }
      }
      return merged
    })
    setEnabled((current) =>
      current === (prev.enabled === true) ? saved.enabled === true : current
    )
    const prevMethodsJSON = JSON.stringify(
      canonicalWithdrawMethods(prev.withdraw_methods)
    )
    const nextMethods = canonicalWithdrawMethods(saved.withdraw_methods)
    setMethods((current) =>
      JSON.stringify(current) === prevMethodsJSON ? nextMethods : current
    )
    const prevNetworksJSON = JSON.stringify(
      canonicalWithdrawNetworks(prev.withdraw_usdt_networks)
    )
    const nextNetworks = canonicalWithdrawNetworks(saved.withdraw_usdt_networks)
    setNetworks((current) =>
      JSON.stringify(current) === prevNetworksJSON ? nextNetworks : current
    )
    previousSaved.current = saved
  }, [saved])

  const savedMethods = saved
    ? canonicalWithdrawMethods(saved.withdraw_methods)
    : []
  const savedNetworks = saved
    ? canonicalWithdrawNetworks(saved.withdraw_usdt_networks)
    : []
  const isDirty =
    !!saved &&
    !!draft &&
    (enabled !== Boolean(saved.enabled) ||
      JSON.stringify(draft) !== JSON.stringify(toDraft(saved)) ||
      JSON.stringify(methods) !== JSON.stringify(savedMethods) ||
      JSON.stringify(networks) !== JSON.stringify(savedNetworks))

  useDraftNavigation(isDirty)

  const verifySettingsChange = (description: string) =>
    verification.requestVerification({
      scope: 'site.owner.manage',
      context: { action: 'referral.config', target: props.siteId ?? 0 },
      title: t('Confirm it is you'),
      description,
    })

  const save = useMutation({
    mutationFn: async ({
      payload,
    }: {
      payload: SiteMarketingUpdate
      feeBaselines: SiteFeeDrafts
    }) => {
      const proof = await verifySettingsChange(
        t('Updating subsite referral settings requires a fresh verification.')
      )
      if (!proof?.proof_token) return false
      await saveOwnerSiteReferral(payload, proof.proof_token)
      return true
    },
    onSuccess: async (submitted) => {
      if (!submitted) return
      resetOnNextSaved.current = true
      await client.invalidateQueries({ queryKey: siteOwnerKeys.all })
      await client.invalidateQueries({
        queryKey: ['adty-site-invite-withdraw-rules'],
      })
      void client.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
      void client.invalidateQueries({ queryKey: adtySiteQueryKey })
      void client.invalidateQueries({ queryKey: referralQueryKeys.all })
      void client.invalidateQueries({ queryKey: ['user', 'self'] })
      void invalidateSidebarBadges(client)
      void getSelf()
        .then((res) => {
          if (res?.success && res.data) {
            useAuthStore.getState().auth.setUser(res.data as AuthUser)
          }
        })
        .catch(() => {})
      toast.success(t('Saved successfully'))
    },
    onError: async (error, submission) => {
      handleServerError(error)
      if (getServerErrorStatus(error) === 409) {
        const latest = await query.refetch()
        if (!latest.isSuccess) return
        setFeeConflicts(
          USDT_NETWORKS.filter((network) => {
            const original = submission.feeBaselines[network]
            const submitted = submission.payload.usdt_network_fees?.[network]
            const committed = latest.data.usdt_network_fees?.[network] ?? ''
            return (
              original !== undefined &&
              submitted !== undefined &&
              !equalNetworkFee(original, committed) &&
              !equalNetworkFee(submitted, committed)
            )
          })
        )
        draftRevision.current = latest.data.revision
      }
    },
  })

  const resume = useMutation({
    mutationFn: async () => {
      const proof = await verifySettingsChange(
        t('Resuming new referral commissions requires a fresh verification.')
      )
      if (!proof?.proof_token) return false
      await resumeOwnerSiteReferral(proof.proof_token)
      return true
    },
    onSuccess: async (submitted) => {
      if (!submitted) return
      await client.invalidateQueries({ queryKey: siteOwnerKeys.all })
      toast.success(t('New referral commissions resumed'))
    },
    onError: (error) => {
      handleServerError(error)
      void query.refetch()
    },
  })

  if (query.isError && !saved) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }
  if (!saved || !draft) return <LoadingState />

  const disabled = Boolean(props.closing) || save.isPending || resume.isPending
  const set = (key: keyof SiteSettingsDraft, value: string) => {
    rememberRevision()
    setDraft((prev) => (prev ? { ...prev, [key]: value } : prev))
  }

  const rateTrimmed = draft.rate_percent.trim()
  const rateMissing = rateTrimmed === ''
  const rateCleared = Boolean(saved.rate_configured) && rateMissing
  const rateInvalid = !rateMissing && !validSiteReferralRatePercent(rateTrimmed)
  const hasFunding = isPositiveDecimalUsd(saved.available_funding_usd ?? '')
  const settlementHeld = saved.funding_pause_reason === 'settlement_hold'
  const fundingPaused =
    saved.enabled === true && saved.funding_status === 'paused'
  const isPreCutover = saved.funding_mode === 'pre_cutover'
  const fundingStartedAtUs = saved.invite_funding_started_at_us ?? 0
  const cannotEnable =
    rateMissing || rateInvalid || !hasFunding || settlementHeld
  const fundingBadge: { label: string; variant: StatusVariant } = {
    label: t('Disabled'),
    variant: 'neutral',
  }
  if (fundingPaused) {
    fundingBadge.label = t('Paused')
    fundingBadge.variant = 'warning'
  } else if (saved.enabled && isPreCutover) {
    fundingBadge.label = t('Legacy mode (pre-cutover)')
    fundingBadge.variant = 'warning'
  } else if (saved.enabled) {
    fundingBadge.label = t('Enabled')
    fundingBadge.variant = 'success'
  }

  const usdtEnabled = methods.includes('usdt')
  const alipayEnabled = methods.includes('alipay')
  const anyCashEnabled = usdtEnabled || alipayEnabled
  const usdtChainError =
    usdtEnabled && networks.length === 0 ? t('Choose at least one chain') : ''
  const minRaw = draft.min_usd.trim()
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

  const committedFees = toDraft(saved)
  const conflicts = feeConflicts.filter(
    (network) => !equalNetworkFee(draft[network], committedFees[network])
  )
  const fees = Object.fromEntries(
    USDT_NETWORKS.map((network) => [
      network,
      conflicts.includes(network) ? committedFees[network] : draft[network],
    ])
  )
  const resolveFeeConflict = (network: UsdtNetwork, useDraft: boolean) => {
    if (useDraft) {
      feeBaselines.current[network] = committedFees[network]
    } else {
      delete feeBaselines.current[network]
      set(network, committedFees[network])
    }
    setFeeConflicts((current) => current.filter((item) => item !== network))
  }
  const invalidFeeNetworks = usdtEnabled
    ? networks.filter((network) => {
        const rawFee = fees[network] ?? ''
        const committedFee = committedFees[network] ?? ''
        const isUnmodifiedLegacy =
          rawFee.trim() === committedFee.trim() &&
          equalNetworkFee(rawFee, committedFee)
        return !isValidNetworkFee(
          rawFee,
          isUnmodifiedLegacy ? 8 : FEE_DECIMAL_PLACES
        )
      })
    : []
  const revertInvalidFeeDrafts = (targetNetworks: readonly UsdtNetwork[]) => {
    const toRevert = targetNetworks.filter(
      (network) =>
        !isValidNetworkFee(draft[network]) &&
        draft[network] !== committedFees[network]
    )
    if (toRevert.length === 0) return
    for (const network of toRevert) {
      delete feeBaselines.current[network]
    }
    setDraft((prev) => {
      if (!prev) return prev
      const nextDraft = { ...prev }
      for (const network of toRevert) {
        nextDraft[network] = committedFees[network]
      }
      return nextDraft
    })
    setFeeConflicts((current) =>
      current.filter((item) => !toRevert.includes(item))
    )
  }
  const cnyVal = Number(draft.cny_rate)
  const cnyMissingError =
    alipayEnabled &&
    (draft.cny_rate.trim() === '' || !Number.isFinite(cnyVal) || !(cnyVal > 0))
      ? t('Not set')
      : ''

  const ruleMin: Record<SiteRuleKey, number> = {
    cookie_ttl_days: 1,
    observation_days: 0,
    cancel_window_minutes: 0,
    self_invite_window_days: 1,
    batch_register_threshold: 1,
    batch_register_window_hours: 1,
  }

  const ruleErrors: Partial<Record<SiteRuleKey, string>> = {}
  for (const key of SITE_RULE_KEYS) {
    if (key === 'observation_days') {
      if (!isValidSiteObservationDays(draft.observation_days)) {
        ruleErrors.observation_days = t('Freeze days must be between 0 and 90')
      }
      continue
    }
    const raw = draft[key].trim()
    if (raw === '') continue
    const n = Number(raw)
    if (!Number.isInteger(n) || n < ruleMin[key]) {
      ruleErrors[key] =
        ruleMin[key] >= 1 && Number.isInteger(n) && n <= 0
          ? t('Must be greater than 0')
          : t('Invalid parameters')
    }
  }
  const hasRuleError = Object.values(ruleErrors).some(Boolean)

  const observationDaysNum = isValidSiteObservationDays(draft.observation_days)
    ? Number(draft.observation_days.trim())
    : Math.max(saved.observation_days ?? DEFAULT_SITE_OBSERVATION_DAYS, 0)
  let enableDescription = ''
  if (settlementHeld) {
    enableDescription = t(
      'Resolve the site settlement hold before starting new referral commissions.'
    )
  } else if (!hasFunding) {
    enableDescription = t(
      'New referral commissions need available earnings or authorized margin.'
    )
  } else if (fundingPaused) {
    enableDescription = t(
      'Funding is available. Resume to start earning new commissions again.'
    )
  } else if (rateMissing) {
    enableDescription = t('Set the default commission rate before enabling.')
  } else if (observationDaysNum > 0) {
    enableDescription = t(
      'Settled hourly on the hour, frozen for {{days}} days before auto-releasing to withdrawable balance.',
      { days: observationDaysNum }
    )
  } else {
    enableDescription = t(
      'Settled hourly on the hour and credited to withdrawable balance immediately.'
    )
  }

  const hasValidationError = Boolean(
    rateCleared ||
    rateInvalid ||
    usdtChainError ||
    minMissingError ||
    invalidFeeNetworks.length > 0 ||
    cnyMissingError ||
    hasRuleError ||
    (enabled && !saved.enabled && cannotEnable)
  )
  const canSave =
    !disabled && !hasValidationError && conflicts.length === 0 && isDirty

  const toggleMethod = (method: CashWithdrawMethod, checked: boolean) => {
    rememberRevision()
    if (method === 'usdt' && !checked) {
      revertInvalidFeeDrafts(USDT_NETWORKS)
    }
    setMethods((prev) => {
      const next = checked
        ? [...prev, method]
        : prev.filter((item) => item !== method)
      return canonicalWithdrawMethods(next)
    })
  }

  const ruleLabels: Record<SiteRuleKey, string> = {
    cookie_ttl_days: t('Referral cookie (days)'),
    observation_days: t('Freeze period (days)'),
    cancel_window_minutes: t('Cancel window (minutes)'),
    self_invite_window_days: t('Self-invite check window (days)'),
    batch_register_threshold: t(
      'Sign-ups from one IP before freezing (min 1; leave blank for platform default)'
    ),
    batch_register_window_hours: t('Batch sign-up window (hours)'),
  }

  const ruleItems = SITE_RULE_KEYS.map((key) => {
    const isFreezeDays = key === 'observation_days'
    return {
      key,
      label: ruleLabels[key],
      value: draft[key],
      min: ruleMin[key],
      max: isFreezeDays ? MAX_SITE_OBSERVATION_DAYS : undefined,
      error: ruleErrors[key],
      placeholder: isFreezeDays
        ? String(DEFAULT_SITE_OBSERVATION_DAYS)
        : t('Not set'),
      hint: isFreezeDays
        ? t(
            '0–90 days (default 7). 0 credits withdrawable balance right after hourly settlement; >0 freezes for that many days before auto-releasing.'
          )
        : undefined,
    }
  })

  return (
    <SettingsSection title={t('Settings')}>
      <form
        className='flex max-w-3xl flex-col gap-6'
        onSubmit={(event) => {
          event.preventDefault()
          if (!canSave) return
          const payload = buildSiteReferralUpdate(
            saved,
            draft,
            enabled,
            methods,
            networks
          )
          if (Object.keys(payload).length === 0) return
          save.mutate({
            payload: {
              ...payload,
              expected_revision: draftRevision.current ?? saved.revision,
            },
            feeBaselines: { ...feeBaselines.current },
          })
        }}
      >
        <div className='border-border flex flex-col gap-3 border-b pb-4'>
          <div className='flex items-center justify-between gap-4'>
            <div className='flex flex-col gap-0.5'>
              <Label htmlFor='site-referral-enabled'>
                {t('Referral program')}
              </Label>
              <span
                id='site-referral-enabled-description'
                className='text-muted-foreground text-sm'
              >
                {enableDescription}
              </span>
            </div>
            <Switch
              id='site-referral-enabled'
              aria-describedby='site-referral-enabled-description'
              checked={enabled}
              disabled={
                disabled || (!enabled && !saved.enabled && cannotEnable)
              }
              onCheckedChange={setEnabled}
            />
          </div>
          {saved.funding_status !== undefined && (
            <div className='bg-muted flex flex-col gap-3 rounded-xl p-4'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <h3 className='text-sm font-semibold'>
                  {t('Referral funding')}
                </h3>
                <StatusBadge copyable={false} {...fundingBadge} />
              </div>
              {saved.enabled && isPreCutover && (
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Running in legacy pre-cutover mode without per-request commission funding reservations. Re-enabling after turning off activates funded reservations.'
                  )}
                </p>
              )}
              {fundingStartedAtUs > 0 && (
                <p className='text-muted-foreground text-xs tabular-nums'>
                  {t('Funded mode active since {{time}} (Asia/Shanghai)', {
                    time: formatShanghaiUnix(
                      Math.floor(fundingStartedAtUs / 1_000_000)
                    ),
                  })}
                </p>
              )}
              <dl className='grid grid-cols-2 gap-x-4 gap-y-3 md:grid-cols-4'>
                <div>
                  <dt className='text-muted-foreground text-sm'>
                    {t('Available for commissions')}
                  </dt>
                  <dd className='font-semibold break-all tabular-nums'>
                    {formatFundingAmount(saved.available_funding_usd)}
                  </dd>
                </div>
                <div>
                  <dt className='text-muted-foreground text-sm'>
                    {t('Available earnings')}
                  </dt>
                  <dd className='break-all tabular-nums'>
                    {formatFundingAmount(saved.available_earnings_usd)}
                  </dd>
                </div>
                <div>
                  <dt className='text-muted-foreground text-sm'>
                    {t('Available authorized margin')}
                  </dt>
                  <dd className='break-all tabular-nums'>
                    {formatFundingAmount(saved.available_margin_usd)}
                  </dd>
                </div>
                <div>
                  <dt className='text-muted-foreground text-sm'>
                    {t('Reserved for commissions')}
                  </dt>
                  <dd className='break-all tabular-nums'>
                    {formatFundingAmount(saved.reserved_funding_usd)}
                  </dd>
                </div>
              </dl>
              {fundingPaused && (
                <div>
                  <Button
                    type='button'
                    variant='outline'
                    disabled={
                      disabled || !enabled || !hasFunding || settlementHeld
                    }
                    onClick={() => resume.mutate()}
                  >
                    {t('Resume new commissions')}
                  </Button>
                </div>
              )}
            </div>
          )}
        </div>

        <fieldset className='space-y-3'>
          <legend className='text-[15px] leading-snug font-semibold tracking-tight'>
            {t('Money (no built-in values)')}
          </legend>
          <div className='grid gap-4 sm:grid-cols-2'>
            <div className='space-y-2'>
              <Label htmlFor='site-policy-rate'>
                {t('Default commission rate (%)')}
              </Label>
              <Input
                id='site-policy-rate'
                disabled={disabled}
                type='number'
                min={0}
                max={MAX_SITE_REFERRAL_RATE_PERCENT}
                step='0.01'
                value={draft.rate_percent}
                placeholder={t('Not set')}
                aria-invalid={rateInvalid || rateCleared}
                onChange={(event) => set('rate_percent', event.target.value)}
              />
              {rateInvalid && (
                <p role='alert' className='text-destructive text-xs'>
                  {t('Commission rate must be between 0% and 30%.')}
                </p>
              )}
              {!rateInvalid && rateCleared && (
                <p role='alert' className='text-destructive text-xs'>
                  {t(
                    'Commission rate cannot be cleared once configured. Set it to 0% to disable commission.'
                  )}
                </p>
              )}
              {!rateInvalid && !rateCleared && rateMissing && (
                <p className='text-warning text-xs'>{t('Not set')}</p>
              )}
              {!rateInvalid && !rateMissing && (
                <p className='text-muted-foreground text-xs'>
                  {t('Up to 30% for subsite invitations.')}
                </p>
              )}
            </div>

            <div className='space-y-2'>
              <Label htmlFor='site-policy-min_usd'>
                {t('Minimum withdrawal (USD)')}
              </Label>
              <Input
                id='site-policy-min_usd'
                disabled={disabled}
                type='number'
                min={0}
                step='0.01'
                value={draft.min_usd}
                placeholder={t('Not set')}
                aria-invalid={Boolean(minMissingError)}
                onChange={(event) => set('min_usd', event.target.value)}
              />
              {minMissingError ? (
                <p className='text-destructive text-xs'>{minMissingError}</p>
              ) : (
                draft.min_usd.trim() === '' && (
                  <p className='text-warning text-xs'>{t('Not set')}</p>
                )
              )}
            </div>
          </div>
        </fieldset>

        <div className='border-border space-y-4 border-t pt-5'>
          <div className='space-y-1'>
            <h3 className='text-[15px] leading-snug font-semibold tracking-tight'>
              {t('Cash withdrawal methods')}
            </h3>
            <p className='text-dim text-[12.5px] leading-relaxed'>
              {t('Transfer to account balance is always enabled.')}
            </p>
          </div>

          <ReferralWithdrawMethodsFields
            idPrefix='site-policy'
            disabled={disabled}
            methods={methods}
            networks={networks}
            fees={fees}
            feeDecimalPlaces={FEE_DECIMAL_PLACES}
            invalidFees={invalidFeeNetworks}
            cnyRate={draft.cny_rate}
            usdtChainError={usdtChainError}
            cnyRateMissingError={cnyMissingError}
            subsectionClassName='bg-muted space-y-4 rounded-[12px] p-4'
            inputClassName='w-40 tabular-nums'
            onToggleMethod={toggleMethod}
            onNetworksChange={(next) => {
              rememberRevision()
              revertInvalidFeeDrafts(
                networks.filter((network) => !next.includes(network))
              )
              setNetworks(next)
            }}
            onFeesChange={(next) => {
              for (const network of USDT_NETWORKS) {
                if (next[network] === fees[network]) continue
                if (equalNetworkFee(next[network], committedFees[network])) {
                  delete feeBaselines.current[network]
                } else if (
                  conflicts.includes(network) ||
                  equalNetworkFee(draft[network], committedFees[network])
                ) {
                  feeBaselines.current[network] = committedFees[network]
                }
                set(network, next[network])
                setFeeConflicts((current) =>
                  current.filter((item) => item !== network)
                )
              }
            }}
            onCnyRateChange={(value) => set('cny_rate', value)}
          />
          {invalidFeeNetworks.map((network) => (
            <p key={network} role='alert' className='text-destructive text-xs'>
              {usdtNetworkLabel(network)} ·{' '}
              {t(
                'Enter a nonnegative fee in plain decimal notation, with up to 12 whole digits and 6 decimal places.'
              )}
            </p>
          ))}
          {conflicts.map((network) => (
            <div key={network} className='space-y-2'>
              <p role='alert' className='text-sm'>
                {t(
                  'The saved {{network}} fee changed to {{saved}} USDT. Your draft is {{draft}} USDT.',
                  {
                    network: usdtNetworkLabel(network),
                    saved: committedFees[network] || '0',
                    draft: draft[network] || '0',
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

        <div className='border-border border-t pt-5'>
          <fieldset className='grid gap-4 sm:grid-cols-3'>
            <legend className='mb-1 text-[15px] leading-snug font-semibold tracking-tight'>
              {t('Rules')}
            </legend>
            <p className='text-muted-foreground col-span-full text-xs'>
              {t(
                'Commissions settle hourly on the hour. Set freeze period to 0 for immediate availability, or 1–90 days to freeze before auto-releasing.'
              )}
            </p>
            <ReferralRuleFieldsGrid
              idPrefix='site-policy'
              disabled={disabled}
              items={ruleItems}
              onChange={(key, value) => set(key as SiteRuleKey, value)}
            />
          </fieldset>
        </div>

        <div>
          <Button variant='brand' type='submit' disabled={!canSave}>
            {t('Save Changes')}
          </Button>
        </div>
      </form>
      <SecureVerificationDialog {...verification.dialogProps} />
    </SettingsSection>
  )
}
