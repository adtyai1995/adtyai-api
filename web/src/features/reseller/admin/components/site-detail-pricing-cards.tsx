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

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery, setAuthQueryData } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  adjustSite,
  getAdminSiteBonusMarginFill,
  getAdminSiteCommissionMargin,
  type getSite,
  saveAdminSiteBonusMarginFill,
  saveAdminSiteCommissionMargin,
  siteAdminKeys,
} from '../api'
import type { AdminSite } from '../types'
import { SwitchRow } from './setting-fields'

/** Root-only per-site supply discount (cost_factor) editor, located in the Level & Supply tab. */
export function SiteSupplyDiscountCard(props: { site: AdminSite }) {
  const { t } = useTranslation()
  const fieldId = useId()
  const queryClient = useQueryClient()
  const user = useAuthStore((state) => state.auth.user)
  const isRoot = user?.role === ROLE.SUPER_ADMIN
  const canAdjust = canAdmin(user, ADTY_PERMISSIONS.SITE_ADJUST)
  const site = props.site

  const savedCostFactor = site.cost_factor ?? ''
  const [costFactor, setCostFactor] = useState(savedCostFactor)
  const [reason, setReason] = useState('')
  const previousSite = useRef(site)

  useEffect(() => {
    const prev = previousSite.current
    if (prev === site) return
    setCostFactor((current) =>
      current === (prev.cost_factor ?? '') ? (site.cost_factor ?? '') : current
    )
    previousSite.current = site
  }, [site])

  const trimmed = costFactor.trim()
  const costFactorChanged = trimmed !== savedCostFactor
  const parsedCostFactor = trimmed === '' ? null : Number(trimmed)
  const costFactorInvalid =
    parsedCostFactor !== null &&
    (!Number.isFinite(parsedCostFactor) || parsedCostFactor <= 0)
  const editable =
    canAdjust &&
    site.status !== 'closed' &&
    site.status !== 'closing' &&
    site.status !== 'deleting'

  const verification = useSecureVerification()
  const save = useMutation({
    mutationFn: async () => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const body: Parameters<typeof adjustSite>[1] = {
        reason: reason.trim(),
      }
      if (trimmed === '') {
        body.clear = ['cost_factor']
      } else {
        body.cost_factor = trimmed
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.adjust',
        context: { site_id: site.id, action: 'adjust' },
        title: t('Confirm it is you'),
        description: t(
          'Updating per-site supply discount requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return adjustSite(site.id, body, proof.proof_token)
    },
    onSuccess: (updated) => {
      if (!updated) return
      setCostFactor(updated.cost_factor ?? '')
      setReason('')
      setAuthQueryData<Awaited<ReturnType<typeof getSite>>>(
        queryClient,
        siteAdminKeys.site(site.id),
        (cached) => (cached ? { ...cached, site: updated } : cached)
      )
      toast.success(t('Saved successfully'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (error) => handleServerError(error),
  })

  if (!isRoot) return null

  return (
    <SettingsSection
      title={t('Per-site supply discount')}
      description={t(
        'Override the site level supply discount for this specific site. Leave empty to follow the site level supply discount.'
      )}
    >
      <form
        className='flex max-w-xl flex-col gap-5'
        onSubmit={(event) => {
          event.preventDefault()
          if (!editable || !costFactorChanged || costFactorInvalid) return
          save.mutate()
        }}
      >
        <dl className='border-border grid grid-cols-2 gap-4 border-b pb-4 text-sm'>
          <div className='flex flex-col gap-1'>
            <dt className='text-dim text-[12px] leading-none'>
              {t('Effective cost factor')}
            </dt>
            <dd className='font-display text-[20px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
              {site.effective_cost_factor ||
                site.cost_factor ||
                site.tier_cost_factor ||
                t('Follow site level')}
            </dd>
          </div>
          <div className='flex flex-col gap-1'>
            <dt className='text-dim text-[12px] leading-none'>
              {t('Site level')}
            </dt>
            <dd className='font-display text-[20px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
              {site.tier_cost_factor || t('Follow site level')}
            </dd>
          </div>
        </dl>

        <div className='space-y-1.5'>
          <Label htmlFor={`${fieldId}-cost-factor`}>{t('Cost factor')}</Label>
          <Input
            id={`${fieldId}-cost-factor`}
            className='sm:max-w-44'
            inputMode='decimal'
            value={costFactor}
            placeholder={t('Follow site level')}
            disabled={!editable || save.isPending}
            aria-invalid={costFactorInvalid}
            onChange={(event) => setCostFactor(event.target.value)}
          />
          {costFactorInvalid ? (
            <p className='text-destructive text-xs'>
              {t('The cost factor must be greater than 0')}
            </p>
          ) : (
            <p className='text-dim text-[12.5px] leading-relaxed'>
              {t(
                'Leave empty to follow the site level supply discount. The owner is notified when it changes.'
              )}
            </p>
          )}
        </div>

        <div className='space-y-1.5'>
          <Label htmlFor={`${fieldId}-reason`}>
            {t('Change note (optional)')}
          </Label>
          <Textarea
            id={`${fieldId}-reason`}
            rows={2}
            disabled={!editable || save.isPending}
            value={reason}
            placeholder={t('Optional audit note for this update')}
            onChange={(event) => setReason(event.target.value)}
          />
        </div>

        {editable && (
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              type='submit'
              variant='brand'
              disabled={
                save.isPending || !costFactorChanged || costFactorInvalid
              }
            >
              {t('Save')}
            </Button>
            {(costFactorChanged || reason !== '') && (
              <Button
                type='button'
                variant='outline'
                disabled={save.isPending}
                onClick={() => {
                  setCostFactor(savedCostFactor)
                  setReason('')
                }}
              >
                {t('Reset')}
              </Button>
            )}
          </div>
        )}
      </form>
      <SecureVerificationDialog {...verification.dialogProps} />
    </SettingsSection>
  )
}

/** Root-only margin coverage policy switches (top-up bonus margin-fill & commission margin-cover). */
export function SiteMarginPoliciesCard(props: {
  siteId: number
  siteStatus?: AdminSite['status']
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const isRoot =
    useAuthStore((state) => state.auth.user?.role) === ROLE.SUPER_ADMIN
  const marginPoliciesReadOnly =
    props.siteStatus === 'closed' || props.siteStatus === 'deleting'

  const bonusMarginFill = useAuthQuery({
    queryKey: siteAdminKeys.list('bonus-margin-fill', { siteId: props.siteId }),
    queryFn: () => getAdminSiteBonusMarginFill(props.siteId),
    enabled: isRoot,
  })
  const commissionMargin = useAuthQuery({
    queryKey: siteAdminKeys.list('commission-margin', { siteId: props.siteId }),
    queryFn: () => getAdminSiteCommissionMargin(props.siteId),
    enabled: isRoot,
  })

  const saveBonusMarginFill = useMutation({
    mutationFn: async (enabled: boolean) => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.bonus_method.write',
        context: { site_id: props.siteId, action: 'margin_fill' },
        title: t('Confirm it is you'),
        description: t(
          'Updating site bonus margin coverage requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await saveAdminSiteBonusMarginFill(
        props.siteId,
        enabled,
        proof.proof_token
      )
      return true
    },
    onSuccess: (saved) => {
      if (!saved) return
      toast.success(t('Saved successfully'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => handleServerError(error),
  })

  const saveCommissionMargin = useMutation({
    mutationFn: async (allowed: boolean) => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.lifecycle',
        context: { site_id: props.siteId, action: 'commission_margin' },
        title: t('Confirm it is you'),
        description: t(
          'Updating site commission margin coverage requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await saveAdminSiteCommissionMargin(
        props.siteId,
        allowed,
        proof.proof_token
      )
      return true
    },
    onSuccess: (saved) => {
      if (!saved) return
      toast.success(t('Saved successfully'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => handleServerError(error),
  })

  if (!isRoot) return null

  return (
    <>
      <SettingsSection
        title={t('Margin coverage policies')}
        description={t(
          'Control whether this site may draw from its open margin cycle when available earnings are insufficient for top-up bonuses or referral commissions.'
        )}
      >
        <div className='flex max-w-2xl flex-col gap-3'>
          {bonusMarginFill.isPending && <LoadingState />}
          {bonusMarginFill.isError && (
            <ErrorState onRetry={() => void bonusMarginFill.refetch()} />
          )}
          {bonusMarginFill.isSuccess && (
            <SwitchRow
              label={t('Allow this site to use margin to cover top-up bonuses')}
              hint={t(
                'When enabled, top-up bonuses can draw from the open margin cycle if available earnings are insufficient.'
              )}
              checked={bonusMarginFill.data.enabled === true}
              disabled={marginPoliciesReadOnly || saveBonusMarginFill.isPending}
              onCheckedChange={(enabled) => {
                if (!marginPoliciesReadOnly) {
                  saveBonusMarginFill.mutate(enabled)
                }
              }}
            />
          )}

          {commissionMargin.isPending && <LoadingState />}
          {commissionMargin.isError && (
            <ErrorState onRetry={() => void commissionMargin.refetch()} />
          )}
          {commissionMargin.isSuccess && (
            <SwitchRow
              label={t('Cover commission from margin')}
              hint={t(
                'After earnings, the open margin cycle can cover the rest. No amount is set here.'
              )}
              checked={commissionMargin.data?.allowed === true}
              disabled={
                marginPoliciesReadOnly || saveCommissionMargin.isPending
              }
              onCheckedChange={(allowed) => {
                if (!marginPoliciesReadOnly) {
                  saveCommissionMargin.mutate(allowed)
                }
              }}
            />
          )}
        </div>
      </SettingsSection>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
