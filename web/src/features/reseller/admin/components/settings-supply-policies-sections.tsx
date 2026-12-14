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
import { ChevronRight, Play } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import {
  MIN_CLOSE_NOTICE_DAYS,
  RULE_KEYS,
  SWITCH_KEYS,
  VISIBILITY_KEYS,
  type ResellerDrafts,
  type RuleKey,
  type SwitchKey,
  type VisibilityKey,
} from '../lib/settings'
import { SwitchRow, TextField } from './setting-fields'

export function SettingsSupplySection(props: {
  drafts: ResellerDrafts
  disabled: boolean
  secretsDisabled: boolean
  canEnable: boolean
  rootsSet: boolean
  enableHint?: string
  partnerRateError: string
  partnerFreezeDaysError: string
  canWriteSecrets: boolean
  runningSettlement: boolean
  onRunSettlement: () => void
  onNavigateSection?: (section: 'settings' | 'domains') => void
  onSet: <K extends keyof ResellerDrafts>(
    key: K,
    value: ResellerDrafts[K]
  ) => void
}) {
  const { t } = useTranslation()
  const { drafts, disabled, secretsDisabled, onSet } = props

  return (
    <>
      <SettingsSection title={t('Supply settings')}>
        <div className='flex max-w-xl flex-col gap-3'>
          <SwitchRow
            label={t('Reseller sites')}
            checked={drafts.enabled}
            disabled={disabled || (!props.canEnable && !drafts.enabled)}
            hint={props.enableHint}
            onCheckedChange={(value) => onSet('enabled', value)}
          />
          {!props.rootsSet && props.onNavigateSection && (
            <div>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => props.onNavigateSection?.('domains')}
              >
                {t('Go to Domains')}
              </Button>
            </div>
          )}
        </div>
      </SettingsSection>

      <SettingsSection
        title={t('Partner referral program')}
        description={t(
          "Configure the official partner contact and the default permanent commission rate paid on referred subsites' net platform supply cost."
        )}
      >
        <fieldset className='grid max-w-3xl gap-4 sm:grid-cols-2'>
          <legend className='sr-only'>{t('Partner referral program')}</legend>
          <TextField
            label={t('Official partner Telegram')}
            placeholder='@your_partner_desk'
            value={drafts.partner_contact_telegram}
            disabled={secretsDisabled}
            onChange={(value) => onSet('partner_contact_telegram', value)}
          >
            <p className='text-muted-foreground text-xs'>
              {t(
                'Shown after an applicant submits a partner application on the main site.'
              )}
            </p>
          </TextField>
          <TextField
            label={t('Default partner referral rate (%)')}
            type='number'
            placeholder='5'
            inputClassName='sm:max-w-44'
            value={drafts.partner_referral_default_rate}
            disabled={secretsDisabled}
            onChange={(value) => onSet('partner_referral_default_rate', value)}
          >
            {props.partnerRateError ? (
              <p className='text-destructive text-xs'>
                {props.partnerRateError}
              </p>
            ) : (
              <p className='text-muted-foreground text-xs'>
                {t(
                  '0–50%. Default is 5% permanent supply commission on referred subsites.'
                )}
              </p>
            )}
          </TextField>
          <TextField
            label={t('Partner referral freeze period (days)')}
            type='number'
            placeholder='7'
            inputClassName='sm:max-w-44'
            value={drafts.partner_referral_freeze_days}
            disabled={secretsDisabled}
            onChange={(value) => onSet('partner_referral_freeze_days', value)}
          >
            {props.partnerFreezeDaysError ? (
              <p className='text-destructive text-xs'>
                {props.partnerFreezeDaysError}
              </p>
            ) : (
              <p className='text-muted-foreground text-xs'>
                {t(
                  '0–90 days (default 7). Settled partner commissions remain frozen during this window before crediting; enter 0 for immediate credit.'
                )}
              </p>
            )}
          </TextField>
        </fieldset>
        {props.canWriteSecrets && (
          <div className='border-border mt-4 flex flex-wrap items-center justify-between gap-3 border-t pt-4'>
            <div className='flex flex-col gap-0.5'>
              <span className='text-sm font-medium'>
                {t('Hourly settlement')}
              </span>
              <span className='text-muted-foreground text-xs'>
                {t(
                  'Run an immediate hourly settlement cycle for site spread, partner commissions, and referral payouts.'
                )}
              </span>
            </div>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.runningSettlement}
              onClick={props.onRunSettlement}
            >
              <Play className='size-3.5' aria-hidden />
              {t('Run hourly settlement now')}
            </Button>
          </div>
        )}
      </SettingsSection>
    </>
  )
}

export function SettingsPoliciesSection(props: {
  drafts: ResellerDrafts
  disabled: boolean
  onSet: <K extends keyof ResellerDrafts>(
    key: K,
    value: ResellerDrafts[K]
  ) => void
}) {
  const { t } = useTranslation()
  const { drafts, disabled, onSet } = props

  const switchLabels: Record<SwitchKey, string> = {
    site_login_only: t('Site customers sign in only on their site'),
    self_use_check_enabled: t('Check for self-use'),
    migration_check_enabled: t('Check for main site migration'),
  }
  const visibilityLabels: Record<VisibilityKey, string> = {
    customer_email: t('Customer email'),
    customer_balance: t('Customer balance'),
    customer_topups: t('Customer top-ups'),
    customer_usage: t('Customer usage'),
    request_logs: t('Request logs'),
    customer_tokens: t('Customer API keys'),
  }

  return (
    <>
      <SettingsSection title={t('Rules')}>
        <fieldset className='grid max-w-3xl gap-3 sm:grid-cols-2'>
          <legend className='sr-only'>{t('Rules')}</legend>
          {SWITCH_KEYS.map((key) => (
            <SwitchRow
              key={key}
              label={switchLabels[key]}
              checked={key === 'site_login_only' ? true : drafts[key]}
              disabled={disabled || key === 'site_login_only'}
              onCheckedChange={(value) => {
                if (key !== 'site_login_only') onSet(key, value)
              }}
            />
          ))}
        </fieldset>
      </SettingsSection>

      <SettingsSection title={t('What site owners can see by default')}>
        <fieldset className='grid max-w-3xl grid-cols-2 gap-4 sm:grid-cols-3'>
          <legend className='sr-only'>
            {t('What site owners can see by default')}
          </legend>
          {VISIBILITY_KEYS.map((key) => (
            <div key={key} className='space-y-2'>
              <Label htmlFor={`reseller-visibility-${key}`}>
                {visibilityLabels[key]}
              </Label>
              <NativeSelect
                id={`reseller-visibility-${key}`}
                value={drafts.visibility[key]}
                disabled={disabled}
                onChange={(event) =>
                  onSet('visibility', {
                    ...drafts.visibility,
                    [key]: event.target.value,
                  })
                }
              >
                {key === 'customer_email' ? (
                  <>
                    <NativeSelectOption value='masked'>
                      {t('Masked')}
                    </NativeSelectOption>
                    <NativeSelectOption value='full'>
                      {t('Full')}
                    </NativeSelectOption>
                  </>
                ) : (
                  <>
                    <NativeSelectOption value='on'>
                      {t('Shown')}
                    </NativeSelectOption>
                    <NativeSelectOption value='off'>
                      {t('Hidden')}
                    </NativeSelectOption>
                  </>
                )}
              </NativeSelect>
            </div>
          ))}
        </fieldset>
      </SettingsSection>
    </>
  )
}

export function SettingsAdvancedSection(props: {
  section: 'supply' | 'domains' | 'policies'
  drafts: ResellerDrafts
  disabled: boolean
  ruleErrors: Partial<Record<RuleKey, string>>
  onSet: <K extends keyof ResellerDrafts>(
    key: K,
    value: ResellerDrafts[K]
  ) => void
}) {
  const { t } = useTranslation()
  const ruleLabels: Record<RuleKey, string> = {
    markup_increase_delay_hours: t(
      'Supply price increase delay (hours, 0 = immediate)'
    ),
    close_notice_days: t('Close notice days (at least 7)'),
    fingerprint_window_days: t('Fingerprint window (days)'),
    customer_lookup_per_hour: t('Customer lookups per hour'),
    max_custom_domains_per_site: t('Custom domains per site'),
    custom_domain_creates_per_hour: t('Custom domains added per hour'),
  }

  return (
    <details className='group border-border bg-card overflow-hidden rounded-[14px] border'>
      <summary className='text-foreground flex cursor-pointer list-none items-center gap-2 px-5 py-4 text-[15px] leading-snug font-semibold tracking-tight sm:px-6 [&::-webkit-details-marker]:hidden'>
        <ChevronRight
          aria-hidden
          className='text-dim size-4 transition-transform group-open:rotate-90'
        />
        {t('Advanced settings')}
      </summary>
      <div className='border-border grid max-w-full gap-4 border-t px-5 py-5 sm:grid-cols-2 sm:px-6 sm:py-6 lg:max-w-3xl lg:border-r-0'>
        {RULE_KEYS.filter((key) => {
          if (key === 'markup_increase_delay_hours') {
            return props.section === 'supply'
          }
          if (
            key === 'max_custom_domains_per_site' ||
            key === 'custom_domain_creates_per_hour'
          ) {
            return props.section === 'domains'
          }
          return props.section === 'policies'
        }).map((key) => (
          <TextField
            key={key}
            type='number'
            inputClassName='sm:max-w-44'
            label={ruleLabels[key]}
            value={props.drafts[key]}
            disabled={props.disabled}
            min={
              key === 'close_notice_days' ? MIN_CLOSE_NOTICE_DAYS : undefined
            }
            step={key === 'close_notice_days' ? 1 : undefined}
            error={props.ruleErrors[key]}
            onChange={(value) => props.onSet(key, value)}
          />
        ))}
      </div>
    </details>
  )
}
