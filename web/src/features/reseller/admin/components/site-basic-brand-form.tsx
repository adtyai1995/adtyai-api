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
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { chatSnapshot } from '@/components/settings/live-chat'
import { LiveChatFields } from '@/components/settings/live-chat-fields'
import { SettingsSection } from '@/components/settings/settings-section'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  BRAND_LIMITS,
  EDITABLE_BRAND_KEYS,
  type EditableBrandKey,
} from '@/features/reseller/shared/brand-fields'
import { useBrandSupport } from '@/features/reseller/shared/use-brand-chat'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { CHAT_FIELDS, type ChatSettings } from '@/lib/site-types'
import { useAuthStore } from '@/stores/auth-store'

import {
  adjustSite,
  clearSiteNotice,
  resumeSiteSettlement,
  reviewSite,
  siteAdminKeys,
} from '../api'
import { VISIBILITY_KEYS } from '../lib/settings'
import { mergeSiteUpdate } from '../lib/site-detail-cache'
import {
  readSiteVisibility,
  serializeSiteVisibility,
  validSiteVisibility,
} from '../lib/site-visibility'
import {
  isValidOptionalHttpsUrl,
  isValidOptionalHttpUrl,
  parseSiteBrand,
  siteNotice,
} from '../lib/sites'
import type { AdminSite, AdminSiteBrand } from '../types'
import { SiteHomeAndOperationsSections } from './site-basic-brand-operations-section'

function readAllowedGroups(raw?: string): string {
  if (!raw) return ''
  try {
    const parsed: unknown = JSON.parse(raw)
    if (Array.isArray(parsed)) {
      return parsed
        .filter((id): id is string => typeof id === 'string')
        .join(', ')
    }
  } catch {
    return raw
  }
  return raw
}

function brandSnapshot(
  brand: AdminSiteBrand
): Record<EditableBrandKey, string> {
  return {
    name: brand.name ?? '',
    title: brand.title ?? '',
    notice: brand.notice ?? '',
    wallet_notice: brand.wallet_notice ?? '',
    voucher_purchase_url: brand.voucher_purchase_url ?? '',
    docs_url: brand.docs_url ?? '',
  }
}

/**
 * Editable Basic & Brand Information form on the dedicated site detail page.
 * Saves all changed fields via PUT /api/adty/admin/sites/:id.
 */
export function SiteBasicBrandForm(props: { site: AdminSite }) {
  const { t } = useTranslation()
  const fieldId = useId()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const user = useAuthStore((state) => state.auth.user)
  const isRoot = user?.role === ROLE.SUPER_ADMIN
  const canAdjust = canAdmin(user, ADTY_PERMISSIONS.SITE_ADJUST)
  const canDelete = canAdmin(user, ADTY_PERMISSIONS.SITE_DELETE)
  const site = props.site

  const [acknowledged, setAcknowledged] = useState<{
    previous: AdminSite
    current: AdminSiteBrand
  } | null>(null)
  const parsedBrand =
    acknowledged?.previous === site
      ? acknowledged.current
      : parseSiteBrand(site.brand)
  const chat = useBrandSupport(parsedBrand, site.status === 'active')
  const canDisableChat =
    isRoot && site.status === 'closing' && chat.value.chat_provider !== 'off'
  const [emergency, setEmergency] = useState<{
    reason: string
    expected: ChatSettings
  } | null>(null)
  const chatChanged =
    emergency &&
    CHAT_FIELDS.some(
      (key) => emergency.expected[key] !== (parsedBrand[key] ?? '')
    )
  const savedBrand = brandSnapshot(parsedBrand)
  const savedHomePage = site.home_page_content ?? ''
  const savedContact = site.contact_info ?? ''
  const savedSeo = Boolean(site.seo_index)
  const savedAllowedGroups = readAllowedGroups(site.allowed_groups)
  const savedVisibility = readSiteVisibility(site.visibility)

  const [brand, setBrand] = useState<Record<EditableBrandKey, string>>(
    () => savedBrand
  )
  const [homePageContent, setHomePageContent] = useState(savedHomePage)
  const [contactInfo, setContactInfo] = useState(savedContact)
  const [seoIndex, setSeoIndex] = useState(savedSeo)
  const [allowedGroups, setAllowedGroups] = useState(savedAllowedGroups)
  const [visibility, setVisibility] = useState(() => savedVisibility)
  const [reason, setReason] = useState('')
  const [takingDown, setTakingDown] = useState(false)
  const [releaseHold, setReleaseHold] = useState('')
  const [releaseReason, setReleaseReason] = useState('')
  const holds =
    site.settle_holds ??
    (site.settle_hold_reason ? { legacy_manual: site.settle_hold_reason } : {})

  const previousSite = useRef(site)
  useEffect(() => {
    const prev = previousSite.current
    if (prev === site) return
    const prevBrand = brandSnapshot(parseSiteBrand(prev.brand))
    const nextBrand = brandSnapshot(parseSiteBrand(site.brand))
    setBrand((current) => {
      const merged = { ...current }
      for (const key of EDITABLE_BRAND_KEYS) {
        if (current[key] === prevBrand[key]) {
          merged[key] = nextBrand[key]
        }
      }
      return merged
    })
    setHomePageContent((current) =>
      current === (prev.home_page_content ?? '')
        ? (site.home_page_content ?? '')
        : current
    )
    setContactInfo((current) =>
      current === (prev.contact_info ?? '')
        ? (site.contact_info ?? '')
        : current
    )
    setSeoIndex((current) =>
      current === Boolean(prev.seo_index) ? Boolean(site.seo_index) : current
    )
    setAllowedGroups((current) =>
      current === readAllowedGroups(prev.allowed_groups)
        ? readAllowedGroups(site.allowed_groups)
        : current
    )
    const prevVis = readSiteVisibility(prev.visibility)
    const nextVis = readSiteVisibility(site.visibility)
    setVisibility((current) => {
      const merged = { ...current }
      for (const key of VISIBILITY_KEYS) {
        if (current[key] === prevVis[key]) {
          merged[key] = nextVis[key]
        }
      }
      return merged
    })
    previousSite.current = site
  }, [site])

  const visibilityValid = validSiteVisibility(site.visibility)
  const changedBrandKeys = EDITABLE_BRAND_KEYS.filter(
    (key) => brand[key] !== savedBrand[key]
  )
  const homePageChanged = homePageContent !== savedHomePage
  const contactChanged = contactInfo !== savedContact
  const seoChanged = seoIndex !== savedSeo
  const allowedGroupsChanged = allowedGroups.trim() !== savedAllowedGroups
  const visibilityChanged = VISIBILITY_KEYS.some(
    (key) => visibility[key] !== savedVisibility[key]
  )

  const otherChanges =
    changedBrandKeys.length > 0 ||
    homePageChanged ||
    contactChanged ||
    seoChanged ||
    allowedGroupsChanged ||
    visibilityChanged

  const hasChanges = chat.dirty || otherChanges
  // A support-only patch leaves historical brand URLs untouched. Do not let
  // native URL validation block it before the submit handler can run.
  const supportOnly = chat.dirty && !otherChanges
  const voucherUrlInvalid = !isValidOptionalHttpUrl(brand.voucher_purchase_url)
  const docsUrlInvalid = !isValidOptionalHttpsUrl(brand.docs_url)

  const brandInvalid =
    chat.invalid || (!supportOnly && (voucherUrlInvalid || docsUrlInvalid))
  const dirty = hasChanges || reason !== ''
  useDraftNavigation(dirty)

  function settlementHoldMessage(reason: string) {
    if (reason === 'operating_shortfall') return t('Operating shortfall')
    if (reason === 'legacy task earnings require finance review') {
      return t('Earnings require finance review')
    }
    // Older persisted holds contain only the two totals.
    const mismatch =
      /^usage earnings ([-\d.]+) do not match durable events ([-\d.]+)(?: \(through ([\d-]+), difference ([\d.]+) USD\))?$/.exec(
        reason
      )
    if (!mismatch) return t('Settlement is on hold: {{reason}}', { reason })
    const [, recorded, expected, day, difference] = mismatch
    return day
      ? t(
          'Settlement is on hold through {{day}}. Daily total: {{recorded}} USD. Event total: {{expected}} USD. Difference: {{difference}} USD.',
          { day, recorded, expected, difference }
        )
      : t(
          'Settlement is on hold. Daily total: {{recorded}} USD. Event total: {{expected}} USD.',
          { recorded, expected }
        )
  }

  const refresh = () => {
    toast.success(t('Saved successfully'))
    setReason('')
    void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
  }

  const review = useMutation({
    mutationFn: async (approve: boolean) => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.lifecycle',
        context: { site_id: site.id, action: 'review' },
        title: t('Confirm it is you'),
        description: t(
          'Reviewing a site application requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return reviewSite(
        site.id,
        {
          approve,
          note: reason.trim(),
        },
        proof.proof_token
      )
    },
    onSuccess: (updated) => {
      if (!updated) return
      refresh()
    },
    onError: (err) => handleServerError(err),
  })

  function siteChanges() {
    const body: Parameters<typeof adjustSite>[1] = {
      reason: reason.trim(),
    }
    const clear: Array<'cost_factor' | 'allowed_groups'> = []
    if (changedBrandKeys.length > 0 || chat.dirty) {
      body.brand = {
        ...Object.fromEntries(changedBrandKeys.map((key) => [key, brand[key]])),
        ...chat.patch,
      }
      if (chat.expected) body.expected_brand = chat.expected
    }
    if (homePageChanged) {
      body.home_page_content = homePageContent
    }
    if (contactChanged) {
      body.contact_info = contactInfo.trim()
    }
    if (seoChanged) {
      body.seo_index = seoIndex
    }
    if (visibilityChanged) {
      body.visibility = serializeSiteVisibility(visibility)
    }
    if (allowedGroupsChanged) {
      if (allowedGroups.trim() === '') {
        clear.push('allowed_groups')
      } else {
        body.allowed_groups = JSON.stringify(
          allowedGroups
            .split(',')
            .map((id) => id.trim())
            .filter(Boolean)
        )
      }
    }
    if (clear.length > 0) {
      body.clear = clear
    }
    return body
  }

  const save = useMutation({
    mutationFn: async (shutdown: typeof emergency) => {
      const actor = useAuthStore.getState().auth.user
      if (shutdown) {
        if (
          !canDisableChat ||
          actor?.role !== ROLE.SUPER_ADMIN ||
          !shutdown.reason.trim() ||
          chatChanged
        ) {
          return null
        }
      } else if (
        site.status !== 'active' ||
        !canAdmin(actor, ADTY_PERMISSIONS.SITE_ADJUST)
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const body = shutdown
        ? {
            reason: shutdown.reason.trim(),
            brand: { chat_provider: 'off' },
            expected_brand: shutdown.expected,
          }
        : siteChanges()
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.adjust',
        context: { site_id: site.id, action: 'adjust' },
        title: t('Confirm it is you'),
        description: t('Updating site settings requires a fresh verification.'),
      })
      if (!proof?.proof_token) return null
      const updated = await adjustSite(site.id, body, proof.proof_token)
      return { updated, body }
    },
    onSuccess: async (result, shutdown) => {
      if (!result) return
      const confirmed = await mergeSiteUpdate(
        queryClient,
        result.updated,
        result.body
      )
      if (confirmed.brand) {
        setAcknowledged({
          previous: site,
          current: { ...parsedBrand, ...confirmed.brand },
        })
        if (shutdown || chat.dirty) chat.reset()
        setBrand((current) => brandSnapshot({ ...current, ...confirmed.brand }))
      }
      if (shutdown) {
        setEmergency(null)
      } else {
        if ('home_page_content' in confirmed) {
          setHomePageContent(confirmed.home_page_content ?? '')
        }
        if ('contact_info' in confirmed) {
          setContactInfo(confirmed.contact_info ?? '')
        }
        if ('seo_index' in confirmed) setSeoIndex(Boolean(confirmed.seo_index))
        if ('allowed_groups' in confirmed) {
          setAllowedGroups(readAllowedGroups(confirmed.allowed_groups))
        }
        if ('visibility' in confirmed) {
          setVisibility(readSiteVisibility(confirmed.visibility))
        }
        setReason('')
      }
      toast.success(t('Saved successfully'))
    },
    onError: (err, shutdown) => {
      handleServerError(err)
      if (shutdown || chat.dirty) {
        void queryClient.invalidateQueries({
          queryKey: siteAdminKeys.site(site.id),
        })
      }
    },
  })

  const settlement = useMutation({
    mutationFn: async () => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.lifecycle',
        context: {
          site_id: site.id,
          action: 'settlement_resume',
          hold_code: releaseHold,
          reason: releaseReason.trim(),
        },
        title: t('Confirm it is you'),
        description: t(
          'Resuming site settlement requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return resumeSiteSettlement(
        site.id,
        { hold_code: releaseHold, reason: releaseReason.trim() },
        proof.proof_token
      )
    },
    onSuccess: async (updated) => {
      if (!updated) return
      setReleaseHold('')
      setReleaseReason('')
      await mergeSiteUpdate(queryClient, updated, 'settlement')
      if (updated.settle_hold_reason) {
        toast.error(settlementHoldMessage(updated.settle_hold_reason))
      } else {
        toast.success(t('Settlement resumed'))
      }
    },
    onError: (err) => handleServerError(err),
  })

  const takedown = useMutation({
    mutationFn: async () => {
      if (
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.SITE_DELETE
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.remove',
        context: {
          action: 'notice_clear',
          target_id: site.id,
          reason: reason.trim(),
        },
        title: t('Confirm it is you'),
        description: t('Updating site settings requires a fresh verification.'),
      })
      if (!proof?.proof_token) return null
      return clearSiteNotice(site.id, reason.trim(), proof.proof_token)
    },
    onSuccess: (result) => {
      if (!result) return
      setTakingDown(false)
      refresh()
    },
    onError: (err) => handleServerError(err),
  })

  const isClosedOrDeleting =
    site.status === 'closed' || site.status === 'deleting'
  const editable = canAdjust && site.status === 'active'
  const busy =
    save.isPending ||
    review.isPending ||
    settlement.isPending ||
    takedown.isPending
  const savedNoticeText = siteNotice(site.brand)

  const handleReset = () => {
    chat.reset()
    setBrand(savedBrand)
    setHomePageContent(savedHomePage)
    setContactInfo(savedContact)
    setSeoIndex(savedSeo)
    setAllowedGroups(savedAllowedGroups)
    setVisibility(savedVisibility)
    setReason('')
  }

  return (
    <>
      <form
        noValidate={supportOnly}
        className='flex flex-col gap-6'
        onSubmit={(event) => {
          event.preventDefault()
          if (
            !editable ||
            busy ||
            !hasChanges ||
            brandInvalid ||
            !visibilityValid
          ) {
            return
          }
          save.mutate(null)
        }}
      >
        {Object.entries(holds).map(([code, detail]) => (
          <Alert key={code} className='border-warning/40 bg-warning/5'>
            <AlertDescription className='flex flex-wrap items-center justify-between gap-2 text-sm'>
              <span>{settlementHoldMessage(detail)}</span>
              {isRoot &&
                site.status !== 'deleting' &&
                code !== 'earning_needs_review' && (
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={busy}
                    onClick={() => {
                      setReleaseHold(code)
                      setReleaseReason('')
                    }}
                  >
                    {t('Resume settlement')}
                  </Button>
                )}
            </AlertDescription>
          </Alert>
        ))}

        {isRoot && site.status === 'pending' && (
          <SettingsSection
            title={t('Pending site application')}
            description={t(
              'Approve or reject this pending site application. Optionally enter a review note.'
            )}
          >
            <div className='flex flex-wrap gap-2'>
              <Button
                type='button'
                variant='brand'
                disabled={busy}
                onClick={() => review.mutate(true)}
              >
                {t('Approve')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={busy}
                onClick={() => review.mutate(false)}
              >
                {t('Reject')}
              </Button>
            </div>
          </SettingsSection>
        )}

        <SettingsSection
          title={t('Brand & Customer Display')}
          description={t(
            'Configure public brand identity, wallet notice, voucher purchase link, and live chat widget.'
          )}
        >
          <div className='grid gap-5'>
            <div className='grid max-w-3xl gap-4 sm:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label htmlFor={`${fieldId}-name`}>{t('Site name')}</Label>
                <Input
                  id={`${fieldId}-name`}
                  maxLength={BRAND_LIMITS.name}
                  disabled={!editable || busy}
                  value={brand.name}
                  onChange={(event) =>
                    setBrand((prev) => ({ ...prev, name: event.target.value }))
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor={`${fieldId}-title`}>{t('Website title')}</Label>
                <Input
                  id={`${fieldId}-title`}
                  maxLength={BRAND_LIMITS.title}
                  disabled={!editable || busy}
                  value={brand.title}
                  onChange={(event) =>
                    setBrand((prev) => ({ ...prev, title: event.target.value }))
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor={`${fieldId}-support-contact`}>
                  {t('Support contact')}
                </Label>
                <Input
                  id={`${fieldId}-support-contact`}
                  maxLength={BRAND_LIMITS.support_contact}
                  disabled={!editable || busy}
                  value={chat.contact}
                  onChange={(event) => chat.onContactChange(event.target.value)}
                />
              </div>
            </div>

            <div className='space-y-1.5'>
              <div className='flex items-center justify-between gap-2'>
                <Label htmlFor={`${fieldId}-notice`}>{t('Notice')}</Label>
                {canDelete && !isClosedOrDeleting && savedNoticeText && (
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={busy || isClosedOrDeleting}
                    onClick={() => setTakingDown(true)}
                  >
                    {t('Take down notice')}
                  </Button>
                )}
              </div>
              <Textarea
                id={`${fieldId}-notice`}
                rows={3}
                maxLength={BRAND_LIMITS.notice}
                disabled={!editable || busy}
                value={brand.notice}
                onChange={(event) =>
                  setBrand((prev) => ({ ...prev, notice: event.target.value }))
                }
              />
            </div>

            <div className='space-y-1.5'>
              <Label htmlFor={`${fieldId}-wallet-notice`}>
                {t('Wallet notice')}
              </Label>
              <Textarea
                id={`${fieldId}-wallet-notice`}
                rows={3}
                maxLength={BRAND_LIMITS.wallet_notice}
                disabled={!editable || busy}
                value={brand.wallet_notice}
                placeholder={t(
                  'Optional announcement displayed on the customer wallet page'
                )}
                onChange={(event) =>
                  setBrand((prev) => ({
                    ...prev,
                    wallet_notice: event.target.value,
                  }))
                }
              />
              <p className='text-muted-foreground text-xs'>
                {t('{{count}} / {{max}} characters', {
                  count: [...brand.wallet_notice].length,
                  max: BRAND_LIMITS.wallet_notice,
                })}
              </p>
            </div>

            <div className='max-w-xl space-y-1.5'>
              <Label htmlFor={`${fieldId}-voucher-url`}>
                {t('Voucher purchase link')}
              </Label>
              <Input
                id={`${fieldId}-voucher-url`}
                type='url'
                maxLength={BRAND_LIMITS.voucher_purchase_url}
                disabled={!editable || busy}
                placeholder='https://...'
                aria-invalid={voucherUrlInvalid}
                value={brand.voucher_purchase_url}
                onChange={(event) =>
                  setBrand((prev) => ({
                    ...prev,
                    voucher_purchase_url: event.target.value,
                  }))
                }
              />
              {voucherUrlInvalid ? (
                <p className='text-destructive text-xs'>
                  {t('Enter a valid http:// or https:// URL')}
                </p>
              ) : (
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Optional external link shown to customers on the wallet page for purchasing redemption codes.'
                  )}
                </p>
              )}
            </div>

            <div className='max-w-xl space-y-1.5'>
              <Label htmlFor={`${fieldId}-docs-url`}>
                {t('Documentation link')}
              </Label>
              <Input
                id={`${fieldId}-docs-url`}
                type='url'
                maxLength={BRAND_LIMITS.docs_url}
                disabled={!editable || busy}
                placeholder='https://...'
                aria-invalid={docsUrlInvalid}
                value={brand.docs_url}
                onChange={(event) =>
                  setBrand((prev) => ({
                    ...prev,
                    docs_url: event.target.value,
                  }))
                }
              />
              {docsUrlInvalid ? (
                <p className='text-destructive text-xs'>
                  {t('Enter a valid https:// URL')}
                </p>
              ) : (
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Optional external https:// documentation link (cannot point to a platform domain); leave empty to use the built-in same-domain /docs/ documentation'
                  )}
                </p>
              )}
            </div>

            <div className='border-t pt-5'>
              <LiveChatFields
                value={chat.value}
                validation={chat.validation}
                disabled={!editable || busy}
                onChange={chat.onChange}
              />
              {canDisableChat && (
                <Button
                  type='button'
                  variant='destructive'
                  className='mt-4'
                  disabled={busy}
                  onClick={() =>
                    setEmergency({
                      reason: '',
                      expected: chatSnapshot(parsedBrand),
                    })
                  }
                >
                  {t('Emergency disable live chat')}
                </Button>
              )}
              {chat.conflicts.length > 0 && (
                <div
                  role='alert'
                  className='mt-3 flex flex-wrap items-center gap-3 text-sm'
                >
                  {chat.conflicts.includes('support_contact') && (
                    <p className='basis-full wrap-anywhere'>
                      {t('Support contact')} · {t('Current value')}:{' '}
                      {parsedBrand.support_contact} · {t('Previous value')}:{' '}
                      {chat.expected?.support_contact}
                    </p>
                  )}
                  {chat.conflicts.some((key) => key !== 'support_contact') &&
                    t('Live chat settings changed elsewhere.')}
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={!editable || busy}
                    onClick={chat.reset}
                  >
                    {t('Reset')}
                  </Button>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={!editable || busy}
                    onClick={chat.keepChanges}
                  >
                    {t('Keep my changes')}
                  </Button>
                </div>
              )}
            </div>
          </div>
        </SettingsSection>

        <SiteHomeAndOperationsSections
          fieldId={fieldId}
          editable={editable}
          busy={busy}
          hasChanges={hasChanges}
          dirty={dirty}
          brandInvalid={brandInvalid}
          visibilityValid={visibilityValid}
          homePageContent={homePageContent}
          contactInfo={contactInfo}
          allowedGroups={allowedGroups}
          seoIndex={seoIndex}
          visibility={visibility}
          reason={reason}
          onHomePageChange={setHomePageContent}
          onContactChange={setContactInfo}
          onAllowedGroupsChange={setAllowedGroups}
          onSeoIndexChange={setSeoIndex}
          onVisibilityChange={setVisibility}
          onReasonChange={setReason}
          onReset={handleReset}
        />
      </form>

      {canDisableChat && emergency && (
        <ConfirmDialog
          open={!verification.isActive}
          onOpenChange={(open) => {
            if (!open && !verification.isActive && !busy) setEmergency(null)
          }}
          title={t('Emergency disable live chat')}
          desc={t(
            'Customers can still use live chat while the site is closing. Disable it immediately?'
          )}
          destructive
          isLoading={save.isPending}
          disabled={!emergency.reason.trim() || !!chatChanged}
          handleConfirm={() => save.mutate(emergency)}
        >
          <Label htmlFor={`${fieldId}-emergency-reason`}>
            {t('Reason (required)')}
          </Label>
          <Textarea
            id={`${fieldId}-emergency-reason`}
            required
            rows={3}
            disabled={busy}
            value={emergency.reason}
            onChange={(event) =>
              setEmergency({ ...emergency, reason: event.target.value })
            }
          />
          {chatChanged && (
            <p role='alert' className='text-destructive text-sm'>
              {t('Live chat settings changed elsewhere.')}
            </p>
          )}
        </ConfirmDialog>
      )}

      <ConfirmDialog
        open={releaseHold !== '' && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !verification.isActive && !settlement.isPending) {
            setReleaseHold('')
          }
        }}
        title={t('Resume settlement')}
        desc={t(
          'Release only the selected hold. Other unresolved holds continue to block settlement and withdrawals.'
        )}
        confirmText={t('Continue')}
        isLoading={settlement.isPending}
        disabled={
          releaseHold === 'legacy_manual' && releaseReason.trim() === ''
        }
        handleConfirm={() => settlement.mutate()}
      >
        <Label htmlFor={`${fieldId}-hold-reason`}>{t('Reason')}</Label>
        <Input
          id={`${fieldId}-hold-reason`}
          value={releaseReason}
          maxLength={2000}
          onChange={(event) => setReleaseReason(event.target.value)}
        />
      </ConfirmDialog>

      <ConfirmDialog
        open={takingDown && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && (verification.isActive || takedown.isPending)) return
          setTakingDown(nextOpen)
        }}
        title={t('Take down notice')}
        desc={t(
          "The notice disappears from the site at once. The owner's other brand settings stay."
        )}
        destructive
        isLoading={takedown.isPending}
        disabled={!canDelete || isClosedOrDeleting}
        handleConfirm={() =>
          canDelete && !isClosedOrDeleting && takedown.mutate()
        }
      />

      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
