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
import { isAxiosError } from 'axios'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import { ROLE } from '@/lib/roles'
import type { VerificationOperation } from '@/lib/secure-verification-types'
import { parsePositiveIntId } from '@/lib/url-validation'
import { useAuthStore } from '@/stores/auth-store'

import {
  createSite,
  getResellerSettings,
  getSiteTiers,
  siteAdminKeys,
} from '../api'
import type {
  AdminSite,
  OpenSitePayload,
  PartnerLeadItem,
  ResellerSettings,
} from '../types'
import {
  OpenSiteConfirmSection,
  OpenSiteDomainSection,
  OpenSiteOwnerSection,
} from './open-site-form-sections'
import {
  OpenSiteResultView,
  type CreatedSiteResult,
} from './open-site-result-view'

const SUBDOMAIN_PATTERN = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const USERNAME_PATTERN = /^[a-zA-Z0-9_.-]{3,20}$/
const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

export function OpenSiteDialog(props: {
  open: boolean
  settings?: ResellerSettings
  initialLead?: PartnerLeadItem | null
  onOpenChange: (open: boolean) => void
  onViewSite?: (site: AdminSite) => void
  onOpened?: (site: AdminSite) => void
}) {
  const { t } = useTranslation()
  const fieldId = useId()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const isRoot =
    useAuthStore((state) => state.auth.user?.role) === ROLE.SUPER_ADMIN

  const [ownerUsername, setOwnerUsername] = useState('')
  const [ownerPassword, setOwnerPassword] = useState('')
  const [ownerEmail, setOwnerEmail] = useState('')
  const [ownerDisplayName, setOwnerDisplayName] = useState('')
  const [subdomainMode, setSubdomainMode] = useState<'auto' | 'custom'>('auto')
  const [subdomain, setSubdomain] = useState('')
  const [rootDomain, setRootDomain] = useState('')
  const [tierCode, setTierCode] = useState('')
  const [tierMode, setTierMode] = useState<'auto' | 'manual'>('auto')
  const [costFactor, setCostFactor] = useState('')
  const [contactInfo, setContactInfo] = useState('')
  const [referrerCode, setReferrerCode] = useState('')
  const [referrerSiteId, setReferrerSiteId] = useState('')
  const [referrerRate, setReferrerRate] = useState('')
  const [confirmed, setConfirmed] = useState(false)
  const [createdResult, setCreatedResult] = useState<CreatedSiteResult | null>(
    null
  )
  const intentRef = useRef<{ payload: string; key: string } | null>(null)

  const fallbackSettingsQuery = useAuthQuery({
    queryKey: siteAdminKeys.settings,
    queryFn: getResellerSettings,
    enabled:
      props.open &&
      isRoot &&
      props.settings === undefined &&
      createdResult === null,
  })
  const resolvedSettings = props.settings ?? fallbackSettingsQuery.data
  const roots = resolvedSettings?.root_domains ?? []
  const automationOn = resolvedSettings?.domain_automation_enabled === true
  const managedRoot = resolvedSettings?.aliyun_domain?.trim() ?? ''
  const effectiveRoot = automationOn
    ? managedRoot || roots[0] || ''
    : rootDomain || roots[0] || ''
  const defaultPartnerRate =
    resolvedSettings?.partner_referral_default_rate ?? 5

  const lead = props.initialLead ?? null

  useEffect(() => {
    if (!props.open || !lead) return
    setContactInfo(
      `${lead.contact_name} (${lead.contact_channel}: ${lead.contact_value})`
    )
    setReferrerCode(lead.referral_code || '')
    setReferrerSiteId(
      lead.referrer_site_id > 0 ? String(lead.referrer_site_id) : ''
    )
    setReferrerRate('')
    setConfirmed(false)
    setCreatedResult(null)
    intentRef.current = null
  }, [props.open, lead])

  const resetForm = () => {
    setOwnerUsername('')
    setOwnerPassword('')
    setOwnerEmail('')
    setOwnerDisplayName('')
    setSubdomainMode('auto')
    setSubdomain('')
    setRootDomain(roots[0] ?? '')
    setTierCode('')
    setTierMode('auto')
    setCostFactor('')
    setContactInfo('')
    setReferrerCode('')
    setReferrerSiteId('')
    setReferrerRate('')
    setConfirmed(false)
    setCreatedResult(null)
    intentRef.current = null
  }

  const tiers = useAuthQuery({
    queryKey: siteAdminKeys.list('tiers', {}),
    queryFn: getSiteTiers,
    enabled: props.open && isRoot && createdResult === null,
  })
  const enabledTiers = (tiers.data ?? []).filter(
    (item) => item.enabled && item.cost_factor
  )

  const trimmedUsername = ownerUsername.trim()
  const trimmedEmail = ownerEmail.trim()
  const trimmedDisplayName = ownerDisplayName.trim()
  const normalizedSub = subdomain.trim().toLowerCase()

  let usernameError = ''
  if (trimmedUsername !== '') {
    if (trimmedUsername.length < 3 || trimmedUsername.length > 20) {
      usernameError = t('Owner username must be 3 to 20 characters')
    } else if (trimmedUsername.includes('@')) {
      usernameError = t('Username cannot contain @')
    } else if (!USERNAME_PATTERN.test(trimmedUsername)) {
      usernameError = t(
        'Owner username may only contain letters, digits, underscores, dots, and hyphens'
      )
    }
  }

  let passwordError = ''
  if (
    ownerPassword !== '' &&
    (ownerPassword.length < 8 || ownerPassword.length > 128)
  ) {
    passwordError = t('Owner password must be 8 to 128 characters')
  }

  const displayNameError =
    trimmedDisplayName.length > 20
      ? t('Display name must be 20 characters or fewer')
      : ''

  const emailError =
    trimmedEmail !== '' && !EMAIL_PATTERN.test(trimmedEmail)
      ? t('Enter a valid email address')
      : ''

  const subdomainError =
    subdomainMode === 'custom' &&
    normalizedSub !== '' &&
    (!SUBDOMAIN_PATTERN.test(normalizedSub) || normalizedSub.startsWith('xn--'))
      ? t(
          'The subdomain may only contain lowercase letters, digits and hyphens, and cannot start or end with a hyphen'
        )
      : ''

  const parsedCostFactor = costFactor.trim() === '' ? null : Number(costFactor)
  const costFactorError =
    parsedCostFactor !== null &&
    (!Number.isFinite(parsedCostFactor) || parsedCostFactor <= 0)
      ? t('The cost factor must be greater than 0')
      : ''

  const trimmedReferrerSiteId = referrerSiteId.trim()
  const parsedReferrerSiteId = parsePositiveIntId(trimmedReferrerSiteId)
  const referrerSiteIdError =
    trimmedReferrerSiteId !== '' && parsedReferrerSiteId === null
      ? t('Enter a valid referrer site ID')
      : ''

  const trimmedReferrerRate = referrerRate.trim()
  let referrerRateError = ''
  if (trimmedReferrerRate !== '') {
    const parsedRate = Number(trimmedReferrerRate)
    if (!Number.isFinite(parsedRate) || parsedRate < 0 || parsedRate > 50) {
      referrerRateError = t('Partner referral rate must be between 0% and 50%')
    }
  }

  const openMutation = useMutation({
    mutationFn: async () => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const body: OpenSitePayload = {
        owner_username: trimmedUsername,
        owner_password: ownerPassword,
        subdomain: subdomainMode === 'custom' ? normalizedSub : '',
      }
      if (trimmedEmail !== '') body.owner_email = trimmedEmail
      if (trimmedDisplayName !== '') {
        body.owner_display_name = trimmedDisplayName
      }
      if (!automationOn && effectiveRoot) body.root_domain = effectiveRoot
      if (costFactor.trim() !== '') body.cost_factor = costFactor.trim()
      if (tierCode !== '') {
        body.tier_code = tierCode
        body.tier_mode = tierMode
      }
      if (contactInfo.trim() !== '') body.contact_info = contactInfo.trim()
      if (lead?.id) body.partner_lead_id = lead.id
      if (referrerCode.trim() !== '') {
        body.referrer_code = referrerCode.trim().toUpperCase()
      }
      if (parsedReferrerSiteId !== null) {
        body.referrer_site_id = parsedReferrerSiteId
      }
      if (trimmedReferrerRate !== '') body.referrer_rate = trimmedReferrerRate
      const serialized = JSON.stringify(body)
      if (intentRef.current?.payload !== serialized) {
        intentRef.current = {
          payload: serialized,
          key: createIdempotencyKey('open'),
        }
      }
      const idempotencyKey = intentRef.current.key
      const verificationContext: Extract<
        VerificationOperation,
        { scope: 'adty.admin.site_create' }
      >['context'] = {
        owner_username: body.owner_username,
        idempotency_key: idempotencyKey,
      }
      if (body.owner_email) {
        verificationContext.owner_email = body.owner_email
      }
      if (body.owner_display_name) {
        verificationContext.owner_display_name = body.owner_display_name
      }
      if (body.subdomain) {
        verificationContext.subdomain = body.subdomain
      }
      if (body.root_domain) {
        verificationContext.root_domain = body.root_domain
      }
      if (body.cost_factor) {
        verificationContext.cost_factor = body.cost_factor
      }
      if (body.tier_code) {
        verificationContext.tier_code = body.tier_code
      }
      if (body.tier_mode) {
        verificationContext.tier_mode = body.tier_mode
      }
      if (body.contact_info) {
        verificationContext.contact_info = body.contact_info
      }
      if (body.partner_lead_id) {
        verificationContext.partner_lead_id = body.partner_lead_id
      }
      if (body.referrer_site_id) {
        verificationContext.referrer_site_id = body.referrer_site_id
      }
      if (body.referrer_code) {
        verificationContext.referrer_code = body.referrer_code
      }
      if (body.referrer_rate) {
        verificationContext.referrer_rate = body.referrer_rate
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site_create',
        context: verificationContext,
        title: t('Confirm it is you'),
        description: t(
          'Opening a reseller site requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return createSite(body, idempotencyKey, proof.proof_token)
    },
    onSuccess: (site) => {
      if (!site) return
      intentRef.current = null
      setCreatedResult({
        site,
        ownerUsername: site.owner_username || trimmedUsername,
        ownerPassword,
      })
      toast.success(t('Site opened'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => {
      if (isAxiosError(error) && error.response?.status === 409) {
        intentRef.current = null
      }
      handleServerError(error)
    },
  })

  const canSubmit =
    trimmedUsername !== '' &&
    usernameError === '' &&
    ownerPassword.length >= 8 &&
    ownerPassword.length <= 128 &&
    passwordError === '' &&
    displayNameError === '' &&
    emailError === '' &&
    confirmed &&
    !openMutation.isPending &&
    !verification.isActive &&
    (subdomainMode === 'auto' || normalizedSub !== '') &&
    subdomainError === '' &&
    costFactorError === '' &&
    referrerSiteIdError === '' &&
    referrerRateError === '' &&
    effectiveRoot !== ''

  const previewWebsiteHost = effectiveRoot
    ? `${subdomainMode === 'custom' && normalizedSub ? normalizedSub : 's********'}.${effectiveRoot}`
    : '-'
  const previewApiHost = effectiveRoot
    ? `api-s<ID>.${effectiveRoot}`
    : t('Configure a custom API domain after opening')

  const selectedTierObj =
    enabledTiers.find((item) => item.code === tierCode) ?? enabledTiers[0]
  let previewCostFactor = '-'
  if (costFactor.trim() !== '') {
    previewCostFactor = `${costFactor.trim()} (${t('Per-site')})`
  } else if (selectedTierObj?.cost_factor) {
    previewCostFactor = `${selectedTierObj.cost_factor} (${selectedTierObj.name})`
  }

  const createdSite = createdResult?.site ?? null

  return (
    <>
      <Dialog
        open={props.open && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (openMutation.isPending || verification.isActive) return
          if (!nextOpen) resetForm()
          props.onOpenChange(nextOpen)
        }}
        title={createdSite ? t('Site opened') : t('Open a reseller site')}
        description={
          createdSite
            ? t(
                'Save the newly created site owner credentials and review the generated site addresses below.'
              )
            : t(
                'Create a dedicated standalone site owner account and configure initial domain and supply settings.'
              )
        }
        contentClassName='sm:max-w-2xl'
        footer={
          createdSite ? (
            <div className='flex flex-wrap justify-end gap-2'>
              <Button
                type='button'
                variant='ghost'
                onClick={() => {
                  resetForm()
                  props.onOpenChange(false)
                }}
              >
                {t('Close')}
              </Button>
              {!lead && (
                <Button type='button' variant='outline' onClick={resetForm}>
                  {t('Open another site')}
                </Button>
              )}
              <Button
                type='button'
                variant='brand'
                onClick={() => {
                  const target = createdSite
                  resetForm()
                  props.onOpenChange(false)
                  ;(props.onViewSite ?? props.onOpened)?.(target)
                }}
              >
                {t('View site details')}
              </Button>
            </div>
          ) : (
            <div className='flex flex-wrap justify-end gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={openMutation.isPending || verification.isActive}
                onClick={() => {
                  if (openMutation.isPending || verification.isActive) return
                  resetForm()
                  props.onOpenChange(false)
                }}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='submit'
                variant='brand'
                form={`${fieldId}-form`}
                disabled={!canSubmit}
              >
                {t('Confirm and open site')}
              </Button>
            </div>
          )
        }
      >
        {createdResult ? (
          <OpenSiteResultView
            result={createdResult}
            automationOn={automationOn}
          />
        ) : (
          <form
            id={`${fieldId}-form`}
            className='flex flex-col gap-5'
            onSubmit={(event) => {
              event.preventDefault()
              if (!canSubmit) return
              openMutation.mutate()
            }}
          >
            {lead && (
              <Alert>
                <AlertDescription className='text-xs'>
                  {t('Approving partner application #{{id}} for {{name}}.', {
                    id: lead.id,
                    name: lead.contact_name,
                  })}
                </AlertDescription>
              </Alert>
            )}
            <OpenSiteOwnerSection
              fieldId={fieldId}
              ownerUsername={ownerUsername}
              ownerPassword={ownerPassword}
              ownerEmail={ownerEmail}
              ownerDisplayName={ownerDisplayName}
              usernameError={usernameError}
              passwordError={passwordError}
              emailError={emailError}
              displayNameError={displayNameError}
              onUsernameChange={(value) => {
                setOwnerUsername(value)
                setConfirmed(false)
              }}
              onPasswordChange={setOwnerPassword}
              onEmailChange={setOwnerEmail}
              onDisplayNameChange={setOwnerDisplayName}
            />
            <OpenSiteDomainSection
              fieldId={fieldId}
              automationOn={automationOn}
              roots={roots}
              effectiveRoot={effectiveRoot}
              subdomainMode={subdomainMode}
              subdomain={subdomain}
              subdomainError={subdomainError}
              previewWebsiteHost={previewWebsiteHost}
              previewApiHost={previewApiHost}
              costFactor={costFactor}
              costFactorError={costFactorError}
              tierCode={tierCode}
              tierMode={tierMode}
              enabledTiers={enabledTiers}
              contactInfo={contactInfo}
              hasLead={Boolean(lead)}
              referrerCode={referrerCode}
              referrerSiteId={referrerSiteId}
              referrerSiteIdError={referrerSiteIdError}
              referrerRate={referrerRate}
              referrerRateError={referrerRateError}
              defaultPartnerRate={defaultPartnerRate}
              onRootDomainChange={setRootDomain}
              onSubdomainModeChange={(mode) => {
                setSubdomainMode(mode)
                if (mode === 'auto') setSubdomain('')
              }}
              onSubdomainChange={setSubdomain}
              onCostFactorChange={setCostFactor}
              onTierCodeChange={setTierCode}
              onTierModeChange={setTierMode}
              onContactInfoChange={setContactInfo}
              onReferrerCodeChange={setReferrerCode}
              onReferrerSiteIdChange={setReferrerSiteId}
              onReferrerRateChange={setReferrerRate}
            />
            <OpenSiteConfirmSection
              fieldId={fieldId}
              trimmedUsername={trimmedUsername}
              usernameValid={trimmedUsername !== '' && usernameError === ''}
              previewCostFactor={previewCostFactor}
              confirmed={confirmed}
              onConfirmedChange={setConfirmed}
            />
          </form>
        )}
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
