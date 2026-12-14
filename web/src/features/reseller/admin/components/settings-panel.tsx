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
import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery, setAuthQueryData } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  checkDomainProvider,
  getResellerSettings,
  runHourlySettlementNow,
  saveResellerSettings,
  siteAdminKeys,
} from '../api'
import {
  buildResellerUpdate,
  cloudflareReady,
  edgeMainlandReady,
  mergeResellerDrafts,
  parseResellerRule,
  RULE_KEYS,
  RULE_MINIMUMS,
  toResellerDrafts,
  type ResellerDrafts,
  type RuleKey,
} from '../lib/settings'
import type { ResellerSettingsUpdate } from '../types'
import { SettingsDomainsSection } from './settings-domains-section'
import {
  resellerFieldLabel,
  resellerWarningText,
  stripSecretSettingsFields,
} from './settings-panel-labels'
import {
  SettingsAdvancedSection,
  SettingsPoliciesSection,
  SettingsSupplySection,
} from './settings-supply-policies-sections'

/**
 * Every adty_reseller_setting key (task 11.9, convention I). Money keys show
 * "Not configured" until set and keep the master switch off; custom domains
 * stay off until Cloudflare is filled in. The server checks the same rules;
 * this only explains them up front.
 */
export function SettingsPanel(props: {
  section: 'supply' | 'domains' | 'policies'
  canWrite: boolean
  canWriteSecrets: boolean
  onNavigateSection?: (section: 'settings' | 'domains') => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const user = useAuthStore((state) => state.auth.user)
  const isRoot = user?.role === ROLE.SUPER_ADMIN
  const canWrite = props.canWrite && isRoot
  const canWriteSecrets = canWrite && props.canWriteSecrets
  // Non-Root authenticated admins are strictly read-only; preserve explicit
  // canWrite+canWriteSecrets only when no user is hydrated in isolated tests.
  const canManageEdge =
    props.canWrite && props.canWriteSecrets && (user === null || isRoot)
  const query = useAuthQuery({
    queryKey: siteAdminKeys.settings,
    queryFn: getResellerSettings,
  })
  const saved = query.data
  const [drafts, setDrafts] = useState<ResellerDrafts | null>(null)

  const [baseline, setBaseline] = useState(saved)
  const editedRuleKeys =
    baseline && drafts
      ? RULE_KEYS.filter((key) => drafts[key] !== String(baseline[key]))
      : []
  const edited = useRef(false)
  const mergeSavedFields = useEffectEvent(() => {
    if (!saved) return
    if (edited.current && baseline && drafts && baseline !== saved) {
      const changes = buildResellerUpdate(baseline, drafts)
      const dirtyKeys = [
        ...Object.keys(changes),
        ...(changes.clear_secrets ?? []),
        ...editedRuleKeys,
      ]
      const mergedBase = {
        ...saved,
        field_versions: { ...saved.field_versions },
      }
      for (const key of dirtyKeys) {
        if (key in baseline) {
          Object.assign(mergedBase, {
            [key]: baseline[key as keyof typeof baseline],
          })
        }
        mergedBase.field_versions[key] = baseline.field_versions?.[key] ?? ''
      }
      setBaseline(mergedBase)
      setDrafts(mergeResellerDrafts(baseline, drafts, saved))
    } else if (!edited.current) {
      setBaseline(saved)
      setDrafts(toResellerDrafts(saved))
    }
  })
  useEffect(() => {
    mergeSavedFields()
  }, [saved])

  const save = useMutation({
    mutationFn: async (body: ResellerSettingsUpdate) => {
      const currentUser = useAuthStore.getState().auth.user
      if (!props.canWrite || currentUser?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const permitted = !props.canWriteSecrets
        ? stripSecretSettingsFields(body)
        : { ...body }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.reseller.settings',
        context: { action: 'update' },
        title: t('Confirm it is you'),
        description: t(
          'Saving reseller settings requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return saveResellerSettings(
        {
          ...permitted,
          expected_versions: baseline?.field_versions,
        },
        proof.proof_token
      )
    },
    onSuccess: (next) => {
      if (!next) return
      edited.current = false
      setBaseline(next)
      setDrafts(toResellerDrafts(next))
      setAuthQueryData(queryClient, siteAdminKeys.settings, next)
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.edgeStatus })
      toast.success(t('Saved successfully'))
    },
    onError: (err) => {
      handleServerError(err)
      void query.refetch()
    },
  })
  const checkProvider = useMutation({
    mutationFn: checkDomainProvider,
    onSuccess: () =>
      toast.success(
        t(
          'Provider configuration is readable; write access and public HTTPS still require verification'
        )
      ),
    onError: (error) => handleServerError(error),
  })
  const runSettlement = useMutation({
    mutationFn: async () => {
      if (
        !props.canWriteSecrets ||
        useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.lifecycle',
        context: { site_id: 0, action: 'hourly_settlement_run' },
        title: t('Confirm it is you'),
        description: t(
          'Triggering an immediate hourly settlement run requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return runHourlySettlementNow(proof.proof_token)
    },
    onSuccess: (result) => {
      if (!result) return
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      toast.success(
        t(
          'Hourly settlement completed ({{slot}}): {{sites}} sites, {{partners}} partner commissions, {{mainRef}} main referrals, {{siteRef}} site referrals.',
          {
            slot: result.hour_slot,
            sites: result.sites_settled,
            partners: result.partner_settled,
            mainRef: result.main_ref_settled,
            siteRef: result.site_ref_settled,
          }
        )
      )
    },
    onError: (error) => handleServerError(error),
  })

  useDraftNavigation(
    !!baseline &&
      !!drafts &&
      (editedRuleKeys.length > 0 ||
        Object.keys(buildResellerUpdate(baseline, drafts)).length > 0)
  )
  if (query.isError && !saved) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }
  if (!baseline || !saved || !drafts) return <LoadingState />

  const disabled = !canWrite || save.isPending
  const secretsDisabled = disabled || !canWriteSecrets
  const set = <K extends keyof ResellerDrafts>(
    key: K,
    value: ResellerDrafts[K]
  ) => {
    edited.current = true
    setDrafts((prev) => (prev ? { ...prev, [key]: value } : prev))
  }
  const patch = buildResellerUpdate(baseline, drafts)
  const ruleErrors: Partial<Record<RuleKey, string>> = {}
  for (const key of editedRuleKeys) {
    if (parseResellerRule(key, drafts[key]) === null) {
      ruleErrors[key] =
        key === 'close_notice_days'
          ? t('Close notice must be a whole number of at least 7 days.')
          : t('Enter a whole number of at least {{min}}', {
              min: RULE_MINIMUMS[key],
            })
    }
  }
  const hasRuleErrors = Object.keys(ruleErrors).length > 0
  const changedKeys = [...Object.keys(patch), ...(patch.clear_secrets ?? [])]
  const conflicts = changedKeys.filter(
    (key) =>
      (saved.field_versions?.[key] ?? '') !==
      (baseline.field_versions?.[key] ?? '')
  )

  const tierReady = Boolean(saved.tier_configured ?? saved.money_configured)
  const rootsSet = drafts.root_domains.trim() !== ''
  const canEnable = tierReady && rootsSet
  const cfReady = cloudflareReady(saved, drafts)
  const edgeReady = edgeMainlandReady(saved, drafts)
  const rawPartnerRate = drafts.partner_referral_default_rate.trim()
  const parsedPartnerRate =
    rawPartnerRate === '' ? null : Number(rawPartnerRate)
  const partnerRateError =
    parsedPartnerRate !== null &&
    (!Number.isFinite(parsedPartnerRate) ||
      parsedPartnerRate < 0 ||
      parsedPartnerRate > 50)
      ? t('Partner referral default rate must be between 0% and 50%')
      : ''
  const rawPartnerFreezeDays = drafts.partner_referral_freeze_days.trim()
  const parsedPartnerFreezeDays =
    rawPartnerFreezeDays === '' ? Number.NaN : Number(rawPartnerFreezeDays)
  const partnerFreezeDaysError =
    rawPartnerFreezeDays === '' ||
    !Number.isInteger(parsedPartnerFreezeDays) ||
    parsedPartnerFreezeDays < 0 ||
    parsedPartnerFreezeDays > 90
      ? t('Partner referral freeze days must be between 0 and 90')
      : ''

  let enableHint: string | undefined
  if (!tierReady) {
    enableHint = t(
      'Add at least one enabled site level with a supply discount below first.'
    )
  } else if (!rootsSet) {
    enableHint = t('Add at least one root domain first.')
  }

  return (
    <>
      <form
        className='flex flex-col gap-4'
        onSubmit={(event) => {
          event.preventDefault()
          if (
            disabled ||
            conflicts.length ||
            partnerRateError ||
            partnerFreezeDaysError ||
            hasRuleErrors ||
            changedKeys.length === 0
          ) {
            return
          }
          save.mutate(patch)
        }}
      >
        {conflicts.length > 0 && (
          <div
            role='alert'
            className='border-warning/50 bg-warning/10 flex flex-col gap-2 rounded-[14px] border px-5 py-4 text-sm'
          >
            <p className='font-medium'>
              {t('These settings have changed')} ·{' '}
              {conflicts.map((key) => resellerFieldLabel(key, t)).join(', ')}
            </p>
            {conflicts
              .filter(
                (key) =>
                  key in saved &&
                  !key.toLowerCase().includes('secret') &&
                  !key.toLowerCase().includes('token')
              )
              .map((key) => (
                <p key={key} className='text-dim text-[13px] break-all'>
                  {resellerFieldLabel(key, t)} · {t('Current value')}{' '}
                  {JSON.stringify(saved[key as keyof typeof saved])}
                </p>
              ))}
            <div className='flex flex-wrap gap-2'>
              <Button
                type='button'
                variant='outline'
                onClick={() => {
                  setDrafts(mergeResellerDrafts(baseline, drafts, saved))
                  setBaseline(saved)
                }}
              >
                {t('Keep my changes')}
              </Button>
              <Button
                type='button'
                variant='ghost'
                onClick={() => {
                  edited.current = false
                  setBaseline(saved)
                  setDrafts(toResellerDrafts(saved))
                }}
              >
                {t('Discard changes')}
              </Button>
            </div>
          </div>
        )}
        {(saved.settings_warnings ?? []).map((warning) => (
          <p key={warning} role='status' className='text-warning text-sm'>
            {resellerWarningText(warning, t)}
          </p>
        ))}

        {props.section === 'supply' && (
          <SettingsSupplySection
            drafts={drafts}
            disabled={disabled}
            secretsDisabled={secretsDisabled}
            canEnable={canEnable}
            rootsSet={rootsSet}
            enableHint={enableHint}
            partnerRateError={partnerRateError}
            partnerFreezeDaysError={partnerFreezeDaysError}
            canWriteSecrets={canWriteSecrets}
            runningSettlement={runSettlement.isPending}
            onRunSettlement={() => runSettlement.mutate()}
            onNavigateSection={props.onNavigateSection}
            onSet={set}
          />
        )}

        {props.section === 'domains' && (
          <SettingsDomainsSection
            saved={saved}
            drafts={drafts}
            disabled={disabled}
            secretsDisabled={secretsDisabled}
            rootsSet={rootsSet}
            cfReady={cfReady}
            edgeReady={edgeReady}
            canManageEdge={canManageEdge}
            checkingProvider={checkProvider.isPending}
            onCheckProvider={(provider) => checkProvider.mutate(provider)}
            onSet={set}
          />
        )}

        {props.section === 'policies' && (
          <SettingsPoliciesSection
            drafts={drafts}
            disabled={disabled}
            onSet={set}
          />
        )}

        <SettingsAdvancedSection
          section={props.section}
          drafts={drafts}
          disabled={disabled}
          ruleErrors={ruleErrors}
          onSet={set}
        />

        {canWrite && (
          <div>
            <Button
              variant='brand'
              type='submit'
              disabled={
                save.isPending ||
                conflicts.length > 0 ||
                partnerRateError !== '' ||
                partnerFreezeDaysError !== '' ||
                hasRuleErrors ||
                changedKeys.length === 0
              }
            >
              {t('Save')}
            </Button>
          </div>
        )}
      </form>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
