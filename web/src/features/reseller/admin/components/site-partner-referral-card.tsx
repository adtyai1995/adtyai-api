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
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { SettingsSection } from '@/components/settings/settings-section'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { parsePositiveIntId } from '@/lib/url-validation'
import { useAuthStore } from '@/stores/auth-store'

import { siteAdminKeys, updateSitePartnerReferral } from '../api'
import type { AdminSite } from '../types'

const LATE_BIND_WINDOW_SECONDS = 7 * 24 * 3600

function canonicalDecimalPercent(raw: string): string {
  const trimmed = raw.trim()
  if (trimmed === '') return ''
  const units = parseUsdUnits(trimmed, {
    allowNegative: false,
    overflow: 'reject',
  })
  return units !== null ? formatUsdUnits(units) : trimmed
}

function partnerStopReasonLabel(
  reason: string | undefined,
  t: (key: string) => string
): string {
  switch (reason) {
    case 'referred_site_closed':
      return t('Referred site closed')
    case 'referrer_site_closed':
      return t('Referrer site closed')
    default:
      return reason || '—'
  }
}

export function SitePartnerReferralCard(props: {
  site: AdminSite
  isRoot: boolean
}) {
  const { site, isRoot } = props
  const { t } = useTranslation()
  const fieldId = useId()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()

  const [bindCode, setBindCode] = useState('')
  const [bindSiteId, setBindSiteId] = useState('')
  const [bindRate, setBindRate] = useState('')
  const [bindReason, setBindReason] = useState('')

  const [rateValue, setRateValue] = useState(site.referrer_rate ?? '')
  const [rateReason, setRateReason] = useState('')

  const [stopDialogOpen, setStopDialogOpen] = useState(false)
  const [stopReason, setStopReason] = useState('')

  useEffect(() => {
    setRateValue(site.referrer_rate ?? '')
  }, [site.id, site.referrer_rate])

  const hasReferrer = Boolean(
    site.referrer_site_id && site.referrer_site_id > 0
  )
  const isStopped = Boolean(
    site.referrer_stopped_at && site.referrer_stopped_at > 0
  )
  const withinLateBindWindow =
    site.created_at > 0 &&
    Math.floor(Date.now() / 1000) - site.created_at <= LATE_BIND_WINDOW_SECONDS
  const canLateBind =
    isRoot &&
    !hasReferrer &&
    !site.referrer_late_bound &&
    site.status === 'active' &&
    withinLateBindWindow
  const canUpdateRate =
    isRoot &&
    hasReferrer &&
    !isStopped &&
    site.status !== 'closed' &&
    site.status !== 'deleting'
  const canStopReferral = isRoot && hasReferrer && !isStopped

  const parsedBindSiteId = parsePositiveIntId(bindSiteId)
  const bindSiteIdError =
    bindSiteId.trim() !== '' && parsedBindSiteId === null
      ? t('Enter a valid referrer site ID')
      : ''

  const parsedBindRate = bindRate.trim() === '' ? null : Number(bindRate)
  const bindRateError =
    parsedBindRate !== null &&
    (!Number.isFinite(parsedBindRate) ||
      parsedBindRate < 0 ||
      parsedBindRate > 50)
      ? t('Partner referral rate must be between 0% and 50%')
      : ''

  const parsedUpdateRate = rateValue.trim() === '' ? null : Number(rateValue)
  const updateRateError =
    parsedUpdateRate !== null &&
    (!Number.isFinite(parsedUpdateRate) ||
      parsedUpdateRate < 0 ||
      parsedUpdateRate > 50)
      ? t('Partner referral rate must be between 0% and 50%')
      : ''

  const runVerifiedPartnerReferralUpdate = async (
    payload: Parameters<typeof updateSitePartnerReferral>[1]
  ) => {
    if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
      throw new Error(t('No permission to perform this action'))
    }
    const proof = await verification.requestVerification({
      scope: 'adty.site_partner_referral.update',
      context: {
        site_id: site.id,
        ...payload,
      },
      title: t('Confirm it is you'),
      description: t(
        'Updating site partner referral settings requires a fresh verification.'
      ),
    })
    if (!proof?.proof_token) return null
    return updateSitePartnerReferral(site.id, payload, proof.proof_token)
  }

  const bindMutation = useMutation({
    mutationFn: () => {
      const payload: Parameters<typeof updateSitePartnerReferral>[1] = {}
      if (bindCode.trim() !== '') {
        payload.bind_referrer_code = bindCode.trim().toUpperCase()
      }
      if (parsedBindSiteId !== null) {
        payload.bind_referrer_site_id = parsedBindSiteId
      }
      if (bindRate.trim() !== '') {
        payload.rate_percent = canonicalDecimalPercent(bindRate)
      }
      if (bindReason.trim() !== '') {
        payload.reason = bindReason.trim()
      }
      return runVerifiedPartnerReferralUpdate(payload)
    },
    onSuccess: (updated) => {
      if (!updated) return
      setBindCode('')
      setBindSiteId('')
      setBindRate('')
      setBindReason('')
      toast.success(t('Partner referrer bound'))
      void queryClient.invalidateQueries({
        queryKey: siteAdminKeys.site(site.id),
      })
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  const rateMutation = useMutation({
    mutationFn: () => {
      const payload: Parameters<typeof updateSitePartnerReferral>[1] = {
        rate_percent: canonicalDecimalPercent(rateValue),
      }
      if (rateReason.trim() !== '') {
        payload.reason = rateReason.trim()
      }
      return runVerifiedPartnerReferralUpdate(payload)
    },
    onSuccess: (updated) => {
      if (!updated) return
      setRateReason('')
      toast.success(t('Partner referral rate updated'))
      void queryClient.invalidateQueries({
        queryKey: siteAdminKeys.site(site.id),
      })
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  const clearRateMutation = useMutation({
    mutationFn: () => {
      const payload: Parameters<typeof updateSitePartnerReferral>[1] = {
        clear_rate: true,
      }
      if (rateReason.trim() !== '') {
        payload.reason = rateReason.trim()
      }
      return runVerifiedPartnerReferralUpdate(payload)
    },
    onSuccess: (updated) => {
      if (!updated) return
      setRateValue('')
      setRateReason('')
      toast.success(t('Partner referral rate reset to platform default'))
      void queryClient.invalidateQueries({
        queryKey: siteAdminKeys.site(site.id),
      })
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  const stopMutation = useMutation({
    mutationFn: () => {
      return runVerifiedPartnerReferralUpdate({
        stop: true,
        reason: stopReason.trim(),
      })
    },
    onSuccess: (updated) => {
      if (!updated) return
      setStopDialogOpen(false)
      setStopReason('')
      toast.success(t('Partner referral payout stopped'))
      void queryClient.invalidateQueries({
        queryKey: siteAdminKeys.site(site.id),
      })
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  let referrerLabel = t('None')
  if (hasReferrer) {
    referrerLabel = site.referrer_site_subdomain
      ? `${site.referrer_site_subdomain} (#${site.referrer_site_id})`
      : `#${site.referrer_site_id}`
  }

  let commissionRateLabel = '—'
  if (hasReferrer) {
    commissionRateLabel =
      site.referrer_rate != null && site.referrer_rate !== ''
        ? `${site.referrer_rate}%`
        : t('Default')
  }

  return (
    <SettingsSection
      title={t('Partner Referral')}
      description={t(
        'Opaque partner code owned by this site and its upstream partner referrer attribution.'
      )}
      bodyClassName='flex flex-col gap-5'
    >
      <dl className='grid gap-4 text-sm sm:grid-cols-2 lg:grid-cols-4'>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>
            {t('Site partner code')}
          </dt>
          <dd className='flex items-center gap-1.5 font-mono text-sm'>
            <span>{site.partner_code || '—'}</span>
            {site.partner_code && (
              <CopyButton
                value={site.partner_code}
                size='icon'
                variant='outline'
                className='size-6'
                aria-label={t('Copy partner code')}
              />
            )}
          </dd>
        </div>

        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>
            {t('Bound referrer')}
          </dt>
          <dd className='flex flex-wrap items-center gap-1.5 font-medium'>
            <span>{referrerLabel}</span>
            {site.referrer_late_bound && (
              <Badge variant='secondary' className='text-[11px]'>
                {t('Late-bound')}
              </Badge>
            )}
          </dd>
        </div>

        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>
            {t('Commission rate')}
          </dt>
          <dd className='font-medium tabular-nums'>{commissionRateLabel}</dd>
        </div>

        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>{t('Bound at')}</dt>
          <dd className='tabular-nums'>
            {site.referrer_bound_at && site.referrer_bound_at > 0
              ? formatTimestamp(site.referrer_bound_at)
              : '—'}
          </dd>
        </div>
      </dl>

      {isStopped && (
        <div className='border-destructive/30 bg-destructive/5 flex flex-col gap-1 rounded-lg border p-3 text-xs'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant='destructive'>{t('Referral payout stopped')}</Badge>
            <span className='text-muted-foreground tabular-nums'>
              {formatTimestamp(site.referrer_stopped_at ?? 0)}
            </span>
          </div>
          <p className='text-muted-foreground break-words'>
            {t('Reason')}:{' '}
            {partnerStopReasonLabel(site.referrer_stop_reason, t)}
          </p>
        </div>
      )}

      {canLateBind && (
        <form
          className='border-border flex flex-col gap-3 border-t pt-4'
          onSubmit={(event) => {
            event.preventDefault()
            if (
              bindMutation.isPending ||
              (bindCode.trim() === '' && parsedBindSiteId === null) ||
              bindSiteIdError !== '' ||
              bindRateError !== ''
            ) {
              return
            }
            bindMutation.mutate()
          }}
        >
          <h4 className='text-sm font-medium'>
            {t('Late-Bind Referrer (7-day window)')}
          </h4>
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor={`${fieldId}-bind-code`}>
                {t('Referrer partner code')}
              </Label>
              <Input
                id={`${fieldId}-bind-code`}
                value={bindCode}
                placeholder='PTN...'
                autoComplete='off'
                onChange={(event) => setBindCode(event.target.value)}
              />
            </div>
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor={`${fieldId}-bind-site-id`}>
                {t('Referrer site ID')}
              </Label>
              <Input
                id={`${fieldId}-bind-site-id`}
                type='number'
                min={1}
                step={1}
                value={bindSiteId}
                placeholder='#'
                aria-invalid={bindSiteIdError !== ''}
                onChange={(event) => setBindSiteId(event.target.value)}
              />
              {bindSiteIdError && (
                <p className='text-destructive text-xs'>{bindSiteIdError}</p>
              )}
            </div>
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor={`${fieldId}-bind-rate`}>
                {t('Custom referral rate (%)')}
              </Label>
              <Input
                id={`${fieldId}-bind-rate`}
                type='number'
                min={0}
                max={50}
                step='any'
                inputMode='decimal'
                value={bindRate}
                placeholder={t('Default')}
                aria-invalid={bindRateError !== ''}
                onChange={(event) => setBindRate(event.target.value)}
              />
              {bindRateError && (
                <p className='text-destructive text-xs'>{bindRateError}</p>
              )}
            </div>
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor={`${fieldId}-bind-reason`}>
                {t('Reason (optional)')}
              </Label>
              <Input
                id={`${fieldId}-bind-reason`}
                value={bindReason}
                placeholder={t('Optional audit note')}
                onChange={(event) => setBindReason(event.target.value)}
              />
            </div>
          </div>
          <div>
            <Button
              type='submit'
              size='sm'
              variant='brand'
              disabled={
                bindMutation.isPending ||
                (bindCode.trim() === '' && parsedBindSiteId === null) ||
                bindSiteIdError !== '' ||
                bindRateError !== ''
              }
            >
              {t('Late-Bind Referrer')}
            </Button>
          </div>
        </form>
      )}

      {(canUpdateRate || canStopReferral) && (
        <div className='border-border flex flex-col gap-4 border-t pt-4'>
          {canUpdateRate && (
            <form
              className='flex flex-wrap items-end gap-3'
              onSubmit={(event) => {
                event.preventDefault()
                if (
                  rateMutation.isPending ||
                  rateValue.trim() === '' ||
                  updateRateError !== ''
                ) {
                  return
                }
                rateMutation.mutate()
              }}
            >
              <div className='flex w-44 flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-update-rate`}>
                  {t('Update Rate (%)')}
                </Label>
                <Input
                  id={`${fieldId}-update-rate`}
                  type='number'
                  min={0}
                  max={50}
                  step='any'
                  inputMode='decimal'
                  value={rateValue}
                  aria-invalid={updateRateError !== ''}
                  onChange={(event) => setRateValue(event.target.value)}
                />
                {updateRateError && (
                  <p className='text-destructive text-xs'>{updateRateError}</p>
                )}
              </div>
              <div className='flex min-w-52 flex-1 flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-rate-reason`}>
                  {t('Reason (optional)')}
                </Label>
                <Input
                  id={`${fieldId}-rate-reason`}
                  value={rateReason}
                  placeholder={t('Optional audit note')}
                  onChange={(event) => setRateReason(event.target.value)}
                />
              </div>
              <Button
                type='submit'
                size='sm'
                variant='brand'
                disabled={
                  rateMutation.isPending ||
                  clearRateMutation.isPending ||
                  rateValue.trim() === '' ||
                  updateRateError !== ''
                }
              >
                {t('Update Rate')}
              </Button>
              {site.referrer_rate != null && site.referrer_rate !== '' && (
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={
                    rateMutation.isPending || clearRateMutation.isPending
                  }
                  onClick={() => clearRateMutation.mutate()}
                >
                  {t('Reset to default')}
                </Button>
              )}
            </form>
          )}

          {canStopReferral && (
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Stopping referral payout permanently halts future partner commissions for this site.'
                )}
              </p>
              <Button
                type='button'
                size='sm'
                variant='destructive'
                disabled={stopMutation.isPending}
                onClick={() => {
                  setStopReason('')
                  setStopDialogOpen(true)
                }}
              >
                {t('Stop Referral Payout')}
              </Button>
            </div>
          )}
        </div>
      )}

      {isRoot && (
        <Dialog
          open={stopDialogOpen && !verification.isActive}
          onOpenChange={(open) => {
            if (stopMutation.isPending || verification.isActive) return
            if (!open) {
              setStopDialogOpen(false)
              setStopReason('')
            }
          }}
          title={t('Stop Referral Payout')}
          description={t(
            'This permanently stops partner referral commissions from this site. Already settled commissions are kept.'
          )}
          contentClassName='sm:max-w-lg'
          footer={
            <div className='flex flex-wrap justify-end gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={stopMutation.isPending || verification.isActive}
                onClick={() => {
                  if (stopMutation.isPending || verification.isActive) return
                  setStopDialogOpen(false)
                  setStopReason('')
                }}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                variant='destructive'
                disabled={
                  stopMutation.isPending ||
                  verification.isActive ||
                  stopReason.trim() === ''
                }
                onClick={() => stopMutation.mutate()}
              >
                {t('Confirm stop payout')}
              </Button>
            </div>
          }
        >
          <div className='flex flex-col gap-2'>
            <Label htmlFor={`${fieldId}-stop-reason`}>{t('Reason')} *</Label>
            <Textarea
              id={`${fieldId}-stop-reason`}
              rows={3}
              value={stopReason}
              placeholder={t('Enter the reason for stopping referral payout')}
              onChange={(event) => setStopReason(event.target.value)}
            />
          </div>
        </Dialog>
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </SettingsSection>
  )
}
