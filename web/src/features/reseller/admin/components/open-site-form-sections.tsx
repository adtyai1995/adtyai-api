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
import { ChevronRight, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  NativeSelect,
  NativeSelectOption,
} from '@/components/ui/native-select'

import type { SiteTier } from '../api'
import { generateOwnerPassword } from '../lib/sites'

export function OpenSiteOwnerSection(props: {
  fieldId: string
  ownerUsername: string
  ownerPassword: string
  ownerEmail: string
  ownerDisplayName: string
  usernameError: string
  passwordError: string
  emailError: string
  displayNameError: string
  onUsernameChange: (value: string) => void
  onPasswordChange: (value: string) => void
  onEmailChange: (value: string) => void
  onDisplayNameChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const { fieldId } = props

  return (
    <section className='flex flex-col gap-3'>
      <div className='flex flex-col gap-1'>
        <h3 className='text-sm font-medium'>
          {t('1. New standalone site owner account')}
        </h3>
        <p className='text-muted-foreground text-xs'>
          {t(
            'A dedicated site owner account is created exclusively for managing this subsite (no main-site customer wallet or self-use API access).'
          )}
        </p>
      </div>
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-owner-username`}>
            {t('Owner username')} *
          </Label>
          <Input
            id={`${fieldId}-owner-username`}
            value={props.ownerUsername}
            maxLength={20}
            autoComplete='off'
            placeholder='partner_admin'
            aria-invalid={props.usernameError !== ''}
            onChange={(event) => props.onUsernameChange(event.target.value)}
          />
          {props.usernameError ? (
            <p className='text-destructive text-xs'>{props.usernameError}</p>
          ) : (
            <p className='text-muted-foreground text-xs'>
              {t('3 to 20 characters (letters, digits, _, ., -, no @)')}
            </p>
          )}
        </div>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-owner-password`}>
            {t('Owner password')} *
          </Label>
          <div className='flex items-center gap-1.5'>
            <PasswordInput
              id={`${fieldId}-owner-password`}
              className='min-w-0 flex-1'
              value={props.ownerPassword}
              maxLength={128}
              autoComplete='new-password'
              placeholder={t('8 to 128 characters')}
              aria-invalid={props.passwordError !== ''}
              onChange={(event) => props.onPasswordChange(event.target.value)}
            />
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => props.onPasswordChange(generateOwnerPassword(16))}
            >
              <RefreshCw className='size-3.5' aria-hidden />
              {t('Generate')}
            </Button>
            {props.ownerPassword && (
              <CopyButton
                value={props.ownerPassword}
                size='icon'
                variant='outline'
                aria-label={t('Copy password')}
              />
            )}
          </div>
          {props.passwordError ? (
            <p className='text-destructive text-xs'>{props.passwordError}</p>
          ) : (
            <p className='text-muted-foreground text-xs'>
              {t(
                '8 to 128 characters. Copy and deliver it securely to the owner.'
              )}
            </p>
          )}
        </div>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-owner-email`}>
            {t('Owner email (optional)')}
          </Label>
          <Input
            id={`${fieldId}-owner-email`}
            type='email'
            value={props.ownerEmail}
            autoComplete='off'
            placeholder='owner@example.com'
            aria-invalid={props.emailError !== ''}
            onChange={(event) => props.onEmailChange(event.target.value)}
          />
          {props.emailError && (
            <p className='text-destructive text-xs'>{props.emailError}</p>
          )}
        </div>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-owner-display-name`}>
            {t('Display name (optional)')}
          </Label>
          <Input
            id={`${fieldId}-owner-display-name`}
            value={props.ownerDisplayName}
            maxLength={20}
            autoComplete='off'
            placeholder={t('Defaults to owner username')}
            aria-invalid={props.displayNameError !== ''}
            onChange={(event) => props.onDisplayNameChange(event.target.value)}
          />
          {props.displayNameError && (
            <p className='text-destructive text-xs'>{props.displayNameError}</p>
          )}
        </div>
      </div>
    </section>
  )
}

export function OpenSiteDomainSection(props: {
  fieldId: string
  automationOn: boolean
  roots: string[]
  effectiveRoot: string
  subdomainMode: 'auto' | 'custom'
  subdomain: string
  subdomainError: string
  previewWebsiteHost: string
  previewApiHost: string
  costFactor: string
  costFactorError: string
  tierCode: string
  tierMode: 'auto' | 'manual'
  enabledTiers: SiteTier[]
  contactInfo: string
  hasLead: boolean
  referrerCode: string
  referrerSiteId: string
  referrerSiteIdError: string
  referrerRate: string
  referrerRateError: string
  defaultPartnerRate: number
  onRootDomainChange: (value: string) => void
  onSubdomainModeChange: (mode: 'auto' | 'custom') => void
  onSubdomainChange: (value: string) => void
  onCostFactorChange: (value: string) => void
  onTierCodeChange: (value: string) => void
  onTierModeChange: (mode: 'auto' | 'manual') => void
  onContactInfoChange: (value: string) => void
  onReferrerCodeChange: (value: string) => void
  onReferrerSiteIdChange: (value: string) => void
  onReferrerRateChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const { fieldId } = props

  return (
    <section className='flex flex-col gap-3 border-t pt-4'>
      <h3 className='text-sm font-medium'>
        {t('2. Domain and initial configuration')}
      </h3>
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-root-domain`}>
            {t('Platform root domain')}
          </Label>
          {props.automationOn ? (
            <Input
              id={`${fieldId}-root-domain`}
              value={props.effectiveRoot}
              disabled
            />
          ) : (
            <NativeSelect
              id={`${fieldId}-root-domain`}
              value={props.effectiveRoot}
              onChange={(event) => props.onRootDomainChange(event.target.value)}
            >
              {props.roots.map((domain) => (
                <NativeSelectOption key={domain} value={domain}>
                  {domain}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
          {props.automationOn && (
            <p className='text-muted-foreground text-xs'>
              {t('Managed automatically by AliDNS and Cloudflare for SaaS.')}
            </p>
          )}
        </div>

        <div className='flex flex-col gap-1.5'>
          <Label>{t('Subdomain allocation')}</Label>
          <div className='flex gap-2'>
            <Button
              type='button'
              size='sm'
              variant={props.subdomainMode === 'auto' ? 'default' : 'outline'}
              onClick={() => props.onSubdomainModeChange('auto')}
            >
              {t('Auto allocate')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant={props.subdomainMode === 'custom' ? 'default' : 'outline'}
              onClick={() => props.onSubdomainModeChange('custom')}
            >
              {t('Custom subdomain')}
            </Button>
          </div>
        </div>
      </div>

      {props.subdomainMode === 'custom' && (
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-subdomain`}>{t('Subdomain label')}</Label>
          <Input
            id={`${fieldId}-subdomain`}
            value={props.subdomain}
            placeholder='partner-a'
            autoComplete='off'
            onChange={(event) => props.onSubdomainChange(event.target.value)}
          />
          {props.subdomainError && (
            <p className='text-destructive text-xs'>{props.subdomainError}</p>
          )}
        </div>
      )}

      <div className='bg-muted/40 grid gap-2 rounded-md border p-3 text-xs sm:grid-cols-2'>
        <div>
          <span className='text-muted-foreground block'>
            {t('Website address preview')}
          </span>
          <span className='font-mono break-all'>
            {props.previewWebsiteHost}
          </span>
        </div>
        <div>
          <span className='text-muted-foreground block'>
            {t('API address preview')}
          </span>
          <span className='font-mono break-all'>{props.previewApiHost}</span>
        </div>
      </div>

      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-cost-factor`}>
            {t('Initial cost factor (optional)')}
          </Label>
          <Input
            id={`${fieldId}-cost-factor`}
            type='number'
            step='any'
            inputMode='decimal'
            value={props.costFactor}
            placeholder={t('Follow site level')}
            onChange={(event) => props.onCostFactorChange(event.target.value)}
          />
          {props.costFactorError && (
            <p className='text-destructive text-xs'>{props.costFactorError}</p>
          )}
        </div>

        <div className='flex flex-col gap-1.5'>
          <Label htmlFor={`${fieldId}-tier`}>
            {t('Initial site level (optional)')}
          </Label>
          <NativeSelect
            id={`${fieldId}-tier`}
            value={props.tierCode}
            onChange={(event) => props.onTierCodeChange(event.target.value)}
          >
            <NativeSelectOption value=''>
              {props.enabledTiers[0]
                ? t('Auto-assign lowest level ({{name}})', {
                    name: props.enabledTiers[0].name,
                  })
                : t('Use automatic level evaluation')}
            </NativeSelectOption>
            {props.enabledTiers.map((tier) => (
              <NativeSelectOption key={tier.code} value={tier.code}>
                {tier.name} ({tier.code}
                {tier.cost_factor ? ` · ${tier.cost_factor}` : ''})
              </NativeSelectOption>
            ))}
          </NativeSelect>
          {props.tierCode !== '' && (
            <NativeSelect
              aria-label={t('Level mode')}
              value={props.tierMode}
              onChange={(event) =>
                props.onTierModeChange(event.target.value as 'auto' | 'manual')
              }
            >
              <NativeSelectOption value='auto'>
                {t('Automatic (can upgrade/downgrade)')}
              </NativeSelectOption>
              <NativeSelectOption value='manual'>
                {t('Manual pin (do not auto-change)')}
              </NativeSelectOption>
            </NativeSelect>
          )}
        </div>
      </div>

      <div className='flex flex-col gap-1.5'>
        <Label htmlFor={`${fieldId}-contact`}>
          {t('Owner contact (optional)')}
        </Label>
        <Input
          id={`${fieldId}-contact`}
          value={props.contactInfo}
          placeholder={t('Telegram, WeChat, or email for operations')}
          onChange={(event) => props.onContactInfoChange(event.target.value)}
        />
      </div>

      <details
        open={props.hasLead}
        className='group border-border rounded-lg border'
      >
        <summary className='flex cursor-pointer list-none items-center gap-2 px-3 py-2.5 text-sm font-medium [&::-webkit-details-marker]:hidden'>
          <ChevronRight
            aria-hidden
            className='text-muted-foreground size-4 transition-transform group-open:rotate-90'
          />
          {t('Partner referrer (optional)')}
        </summary>
        <div className='border-border grid gap-3 border-t p-3 sm:grid-cols-3'>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor={`${fieldId}-referrer-code`}>
              {t('Referrer partner code')}
            </Label>
            <Input
              id={`${fieldId}-referrer-code`}
              value={props.referrerCode}
              placeholder='PTN...'
              autoComplete='off'
              onChange={(event) =>
                props.onReferrerCodeChange(event.target.value)
              }
            />
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor={`${fieldId}-referrer-site-id`}>
              {t('Referrer site ID')}
            </Label>
            <Input
              id={`${fieldId}-referrer-site-id`}
              type='number'
              min={1}
              step={1}
              value={props.referrerSiteId}
              placeholder='#'
              aria-invalid={props.referrerSiteIdError !== ''}
              onChange={(event) =>
                props.onReferrerSiteIdChange(event.target.value)
              }
            />
            {props.referrerSiteIdError && (
              <p className='text-destructive text-xs'>
                {props.referrerSiteIdError}
              </p>
            )}
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor={`${fieldId}-referrer-rate`}>
              {t('Custom referral rate (%)')}
            </Label>
            <Input
              id={`${fieldId}-referrer-rate`}
              type='number'
              min={0}
              max={50}
              step='any'
              inputMode='decimal'
              value={props.referrerRate}
              placeholder={t('Default {{rate}}%', {
                rate: props.defaultPartnerRate,
              })}
              aria-invalid={props.referrerRateError !== ''}
              onChange={(event) =>
                props.onReferrerRateChange(event.target.value)
              }
            />
            {props.referrerRateError && (
              <p className='text-destructive text-xs'>
                {props.referrerRateError}
              </p>
            )}
          </div>
        </div>
      </details>
    </section>
  )
}

export function OpenSiteConfirmSection(props: {
  fieldId: string
  trimmedUsername: string
  usernameValid: boolean
  previewCostFactor: string
  confirmed: boolean
  onConfirmedChange: (value: boolean) => void
}) {
  const { t } = useTranslation()

  return (
    <section className='border-warning/40 bg-warning/5 flex flex-col gap-3 rounded-lg border p-3'>
      <div className='text-xs'>
        <p className='font-medium'>{t('3. Confirm site creation')}</p>
        <ul className='text-muted-foreground mt-1 list-disc space-y-1 pl-4'>
          <li>
            {t(
              'A standalone owner account will be bound permanently to this site and cannot be replaced later.'
            )}
          </li>
          <li>
            {t('Effective cost factor')}: {props.previewCostFactor}
          </li>
        </ul>
      </div>
      {props.usernameValid ? (
        <div className='flex items-center gap-2'>
          <Checkbox
            id={`${props.fieldId}-confirm`}
            checked={props.confirmed}
            onCheckedChange={(value) => props.onConfirmedChange(value === true)}
          />
          <Label htmlFor={`${props.fieldId}-confirm`} className='text-sm'>
            {t('Confirm creating standalone site owner {{name}}', {
              name: props.trimmedUsername,
            })}
          </Label>
        </div>
      ) : (
        <p className='text-muted-foreground text-xs'>
          {t('Enter a valid owner username above to enable confirmation.')}
        </p>
      )}
    </section>
  )
}
