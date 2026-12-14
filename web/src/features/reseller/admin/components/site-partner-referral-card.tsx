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
import { PageSwitcher } from '@/components/data-table'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import {
  formatUsd,
  formatUsdUnits,
  isNegativeAmount,
  parseUsdUnits,
} from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { parsePositiveIntId } from '@/lib/url-validation'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  getAdminSitePartnerEarnings,
  siteAdminKeys,
  updateSitePartnerReferral,
  voidAdminPartnerCommission,
} from '../api'
import type { AdminSite, AdminSitePartnerEarningItem } from '../types'

const LATE_BIND_WINDOW_SECONDS = 7 * 24 * 3600
const PARTNER_EARNINGS_PAGE_SIZE = 10
const RATE_DECIMAL_PATTERN = /^\d+(\.\d{1,6})?$/

function canonicalDecimalPercent(raw: string): string {
  const trimmed = raw.trim()
  if (trimmed === '') return ''
  const units = parseUsdUnits(trimmed, {
    allowNegative: false,
    maxDecimals: 6,
    overflow: 'reject',
  })
  return units !== null ? formatUsdUnits(units) : trimmed
}

function validatePartnerRateInput(
  raw: string,
  t: (key: string) => string
): string {
  const trimmed = raw.trim()
  if (trimmed === '') return ''
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed) || parsed < 0 || parsed > 50) {
    return t('Partner referral rate must be between 0% and 50%')
  }
  if (!RATE_DECIMAL_PATTERN.test(trimmed)) {
    return t('Partner referral rate can have at most 6 decimal places')
  }
  return ''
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

function effectiveRateSourceLabel(
  source: AdminSite['effective_referrer_rate_source'],
  t: (key: string) => string
): string {
  switch (source) {
    case 'site_override':
      return t('Site override')
    case 'tier':
      return t('Site level')
    case 'global_default':
      return t('Global default')
    default:
      return ''
  }
}

function PartnerCommissionStatusBadge(props: { status: string }) {
  const { t } = useTranslation()
  switch (props.status) {
    case 'pending':
      return (
        <Badge
          variant='outline'
          className='border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400'
        >
          {t('Frozen')}
        </Badge>
      )
    case 'settled':
      return (
        <Badge
          variant='outline'
          className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
        >
          {t('Credited')}
        </Badge>
      )
    case 'void':
      return <Badge variant='destructive'>{t('Voided')}</Badge>
    default:
      return <Badge variant='secondary'>{props.status}</Badge>
  }
}

export function SitePartnerReferralCard(props: {
  site: AdminSite
  isRoot: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const fieldId = useId()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()

  const [bindCode, setBindCode] = useState('')
  const [bindSiteId, setBindSiteId] = useState('')
  const [bindRate, setBindRate] = useState('')
  const [bindReason, setBindReason] = useState('')

  const [rateValue, setRateValue] = useState(props.site.referrer_rate ?? '')
  const [rateReason, setRateReason] = useState('')

  const [stopDialogOpen, setStopDialogOpen] = useState(false)
  const [stopReason, setStopReason] = useState('')
  const [stopVoidPending, setStopVoidPending] = useState(false)

  const [earningsRole, setEarningsRole] = useState<'referrer' | 'referred'>(
    'referrer'
  )
  const [earningsPage, setEarningsPage] = useState(1)
  const [voidingRow, setVoidingRow] =
    useState<AdminSitePartnerEarningItem | null>(null)
  const [voidReason, setVoidReason] = useState('')

  useEffect(() => {
    setRateValue(props.site.referrer_rate ?? '')
  }, [props.site.id, props.site.referrer_rate])

  useEffect(() => {
    setEarningsPage(1)
  }, [props.site.id])

  const hasReferrer = Boolean(
    props.site.referrer_site_id && props.site.referrer_site_id > 0
  )
  const isStopped = Boolean(
    props.site.referrer_stopped_at && props.site.referrer_stopped_at > 0
  )
  const withinLateBindWindow =
    props.site.created_at > 0 &&
    Math.floor(Date.now() / 1000) - props.site.created_at <=
      LATE_BIND_WINDOW_SECONDS
  const canLateBind =
    props.isRoot &&
    !hasReferrer &&
    !props.site.referrer_late_bound &&
    props.site.status === 'active' &&
    withinLateBindWindow
  const canUpdateRate =
    props.isRoot &&
    hasReferrer &&
    !isStopped &&
    props.site.status !== 'closed' &&
    props.site.status !== 'deleting'
  const canStopReferral = props.isRoot && hasReferrer && !isStopped
  const retainedBasis = props.site.referrer_inheritance_basis
  const canResetRate = Boolean(props.site.referrer_rate || retainedBasis)

  const earningsQuery = useAuthQuery({
    queryKey: siteAdminKeys.list('partner-earnings', {
      siteId: props.site.id,
      role: earningsRole,
      page: earningsPage,
    }),
    queryFn: () =>
      getAdminSitePartnerEarnings(
        props.site.id,
        earningsRole,
        earningsPage,
        PARTNER_EARNINGS_PAGE_SIZE
      ),
    enabled: props.isRoot,
  })

  const parsedBindSiteId = parsePositiveIntId(bindSiteId)
  const bindSiteIdError =
    bindSiteId.trim() !== '' && parsedBindSiteId === null
      ? t('Enter a valid referrer site ID')
      : ''

  const bindRateError = validatePartnerRateInput(bindRate, t)
  const updateRateError = validatePartnerRateInput(rateValue, t)

  const runVerifiedPartnerReferralUpdate = async (
    payload: Parameters<typeof updateSitePartnerReferral>[1]
  ) => {
    if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
      throw new Error(t('No permission to perform this action'))
    }
    const proof = await verification.requestVerification({
      scope: 'adty.site_partner_referral.update',
      context: {
        site_id: props.site.id,
        ...payload,
      },
      title: t('Confirm it is you'),
      description: t(
        'Updating site partner referral settings requires a fresh verification.'
      ),
    })
    if (!proof?.proof_token) return null
    return updateSitePartnerReferral(props.site.id, payload, proof.proof_token)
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
        queryKey: siteAdminKeys.site(props.site.id),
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
        queryKey: siteAdminKeys.site(props.site.id),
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
      toast.success(t('Partner referral rate now follows the current policy'))
      void queryClient.invalidateQueries({
        queryKey: siteAdminKeys.site(props.site.id),
      })
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  const stopMutation = useMutation({
    mutationFn: () => {
      const payload: Parameters<typeof updateSitePartnerReferral>[1] = {
        stop: true,
        reason: stopReason.trim(),
      }
      if (stopVoidPending) {
        payload.void_pending = true
      }
      return runVerifiedPartnerReferralUpdate(payload)
    },
    onSuccess: (updated) => {
      if (!updated) return
      setStopDialogOpen(false)
      setStopReason('')
      setStopVoidPending(false)
      toast.success(t('Partner referral payout stopped'))
      void queryClient.invalidateQueries({
        queryKey: siteAdminKeys.site(props.site.id),
      })
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  const voidMutation = useMutation({
    mutationFn: async () => {
      if (!voidingRow) {
        throw new Error(t('Invalid parameters'))
      }
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const trimmedReason = voidReason.trim()
      if (trimmedReason === '') {
        throw new Error(t('A reason is required to void partner commission'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: {
          action: 'partner_commission_void',
          target_id: voidingRow.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Voiding a frozen partner commission requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return voidAdminPartnerCommission(
        voidingRow.id,
        trimmedReason,
        proof.proof_token
      )
    },
    onSuccess: (res) => {
      if (!res) return
      setVoidingRow(null)
      setVoidReason('')
      toast.success(t('Partner commission voided'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (err) => handleServerError(err),
  })

  let referrerLabel = t('None')
  if (hasReferrer) {
    referrerLabel = props.site.referrer_site_subdomain
      ? `${props.site.referrer_site_subdomain} (#${props.site.referrer_site_id})`
      : `#${props.site.referrer_site_id}`
  }

  let commissionRateLabel = '—'
  let commissionRateSourceLabel = ''
  if (hasReferrer) {
    const effectiveRate =
      props.site.effective_referrer_rate != null &&
      props.site.effective_referrer_rate !== ''
        ? props.site.effective_referrer_rate
        : props.site.referrer_rate
    commissionRateLabel =
      effectiveRate != null && effectiveRate !== ''
        ? `${effectiveRate}%`
        : t('Default')
    commissionRateSourceLabel = effectiveRateSourceLabel(
      props.site.effective_referrer_rate_source,
      t
    )
  }

  const earningRows = Array.isArray(earningsQuery.data?.items)
    ? earningsQuery.data.items
    : []
  const formatMoney = (value: string | undefined) => {
    if (value == null || value === '') return '—'
    const num = Number(value)
    return Number.isFinite(num) ? formatUsd(num, locale) : value
  }
  const amountCell = (value: string | undefined) => (
    <span
      className={cn(
        'tabular-nums',
        isNegativeAmount(value) && 'text-destructive'
      )}
    >
      {formatMoney(value)}
    </span>
  )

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
            <span>{props.site.partner_code || '—'}</span>
            {props.site.partner_code && (
              <CopyButton
                value={props.site.partner_code}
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
            {props.site.referrer_late_bound && (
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
          <dd className='flex flex-wrap items-center gap-1.5 font-medium tabular-nums'>
            <span>{commissionRateLabel}</span>
            {commissionRateSourceLabel && (
              <Badge variant='secondary' className='text-[11px]'>
                {commissionRateSourceLabel}
              </Badge>
            )}
            {hasReferrer && retainedBasis && (
              <span className='text-muted-foreground text-xs'>
                {retainedBasis.source === 'tier'
                  ? t('Retained level: {{code}}', {
                      code: retainedBasis.tier_code || '—',
                    })
                  : t('Retained global default')}
              </span>
            )}
          </dd>
        </div>

        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>{t('Bound at')}</dt>
          <dd className='tabular-nums'>
            {props.site.referrer_bound_at && props.site.referrer_bound_at > 0
              ? formatTimestamp(props.site.referrer_bound_at)
              : '—'}
          </dd>
        </div>
      </dl>

      {isStopped && (
        <div className='border-destructive/30 bg-destructive/5 flex flex-col gap-1 rounded-lg border p-3 text-xs'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant='destructive'>{t('Referral payout stopped')}</Badge>
            <span className='text-muted-foreground tabular-nums'>
              {formatTimestamp(props.site.referrer_stopped_at ?? 0)}
            </span>
          </div>
          <p className='text-muted-foreground break-words'>
            {t('Reason')}:{' '}
            {partnerStopReasonLabel(props.site.referrer_stop_reason, t)}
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
              {canResetRate && (
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={
                    rateMutation.isPending || clearRateMutation.isPending
                  }
                  onClick={() => clearRateMutation.mutate()}
                >
                  {t('Follow current policy')}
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
                  setStopVoidPending(false)
                  setStopDialogOpen(true)
                }}
              >
                {t('Stop Referral Payout')}
              </Button>
            </div>
          )}
        </div>
      )}

      {props.isRoot && (
        <div className='border-border flex flex-col gap-3 border-t pt-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <h4 className='text-sm font-medium'>
              {t('Partner referral commission records')}
            </h4>
            <div className='flex flex-wrap items-center gap-1.5'>
              <Button
                type='button'
                size='sm'
                variant={earningsRole === 'referrer' ? 'secondary' : 'outline'}
                onClick={() => {
                  setEarningsRole('referrer')
                  setEarningsPage(1)
                }}
              >
                {t('As referrer site')}
              </Button>
              <Button
                type='button'
                size='sm'
                variant={earningsRole === 'referred' ? 'secondary' : 'outline'}
                onClick={() => {
                  setEarningsRole('referred')
                  setEarningsPage(1)
                }}
              >
                {t('As referred site')}
              </Button>
            </div>
          </div>

          {earningsQuery.isError && (
            <ErrorState onRetry={() => void earningsQuery.refetch()} />
          )}
          {!earningsQuery.isError && earningsQuery.isPending && (
            <LoadingState />
          )}
          {!earningsQuery.isError && !earningsQuery.isPending && (
            <>
              <StaticDataTable
                tableClassName='min-w-[820px]'
                tableProps={{
                  'aria-label': t('Partner referral commission records'),
                }}
                data={earningRows}
                getRowKey={(row) => String(row.id)}
                emptyContent={
                  <EmptyState
                    className='min-h-24'
                    title={t('No partner commission records yet')}
                  />
                }
                columns={[
                  {
                    id: 'hour-slot',
                    header: t('Hour slot'),
                    cell: (row) => (
                      <span className='font-mono text-xs'>{row.hour_slot}</span>
                    ),
                  },
                  {
                    id: 'counterparty',
                    header:
                      earningsRole === 'referrer'
                        ? t('Referred site')
                        : t('Referrer site'),
                    cell: (row) => {
                      const targetId =
                        earningsRole === 'referrer'
                          ? row.referred_site_id
                          : row.referrer_site_id
                      const targetSub =
                        earningsRole === 'referrer'
                          ? row.referred_site_subdomain
                          : row.referrer_site_subdomain
                      return (
                        <span className='font-mono text-xs'>
                          {targetSub
                            ? `${targetSub} (#${targetId})`
                            : `#${targetId}`}
                        </span>
                      )
                    },
                  },
                  {
                    id: 'supply-net',
                    header: t('Net supply cost'),
                    cell: (row) => amountCell(row.supply_net_usd),
                  },
                  {
                    id: 'rate',
                    header: t('Rate'),
                    cellClassName: 'tabular-nums',
                    cell: (row) => `${row.rate_percent}%`,
                  },
                  {
                    id: 'gross',
                    header: t('Gross commission'),
                    cell: (row) => amountCell(row.gross_commission_usd),
                  },
                  {
                    id: 'offset-applied',
                    header: t('Offset applied'),
                    cell: (row) => amountCell(row.offset_applied_usd),
                  },
                  {
                    id: 'credited',
                    header: t('Credited'),
                    cell: (row) => amountCell(row.credited_usd),
                  },
                  {
                    id: 'pending-net',
                    header: t('Pending net'),
                    cell: (row) => amountCell(row.pending_net_usd),
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    cell: (row) => (
                      <PartnerCommissionStatusBadge status={row.status} />
                    ),
                  },
                  {
                    id: 'release-at',
                    header: t('Release time'),
                    cell: (row) => {
                      let ts = 0
                      if (row.status === 'pending' && row.available_at > 0) {
                        ts = row.available_at
                      } else if (
                        row.status === 'settled' &&
                        row.settled_at > 0
                      ) {
                        ts = row.settled_at
                      }
                      return (
                        <span className='text-xs tabular-nums'>
                          {ts > 0 ? formatTimestamp(ts) : '—'}
                        </span>
                      )
                    },
                  },
                  {
                    id: 'actions',
                    header: t('Actions'),
                    className: 'text-right',
                    cellClassName: 'text-right',
                    cell: (row) =>
                      row.status === 'pending' ? (
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          className='text-destructive hover:text-destructive h-7 px-2.5 text-xs'
                          onClick={() => {
                            setVoidReason('')
                            setVoidingRow(row)
                          }}
                        >
                          {t('Void')}
                        </Button>
                      ) : (
                        <span className='text-muted-foreground text-xs'>—</span>
                      ),
                  },
                ]}
              />
              <PageSwitcher
                page={earningsPage}
                total={earningsQuery.data?.total ?? 0}
                pageSize={PARTNER_EARNINGS_PAGE_SIZE}
                onPageChange={setEarningsPage}
              />
            </>
          )}
        </div>
      )}

      {props.isRoot && (
        <Dialog
          open={stopDialogOpen && !verification.isActive}
          onOpenChange={(open) => {
            if (stopMutation.isPending || verification.isActive) return
            if (!open) {
              setStopDialogOpen(false)
              setStopReason('')
              setStopVoidPending(false)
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
                  setStopVoidPending(false)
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
          <div className='flex flex-col gap-3'>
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
            <div className='flex items-start gap-2.5'>
              <Checkbox
                id={`${fieldId}-stop-void-pending`}
                checked={stopVoidPending}
                onCheckedChange={(checked) =>
                  setStopVoidPending(checked === true)
                }
              />
              <Label
                htmlFor={`${fieldId}-stop-void-pending`}
                className='text-sm leading-snug font-normal'
              >
                {t(
                  'Also void all frozen (unreleased) partner commissions for this site'
                )}
              </Label>
            </div>
          </div>
        </Dialog>
      )}

      {props.isRoot && (
        <Dialog
          open={voidingRow !== null && !verification.isActive}
          onOpenChange={(open) => {
            if (voidMutation.isPending || verification.isActive) return
            if (!open) {
              setVoidingRow(null)
              setVoidReason('')
            }
          }}
          title={t('Void frozen partner commission #{{id}}', {
            id: voidingRow?.id ?? 0,
          })}
          description={
            voidingRow
              ? t(
                  'Hour slot {{slot}} · Pending net {{pending}} (Gross {{gross}})',
                  {
                    slot: voidingRow.hour_slot,
                    pending: formatMoney(voidingRow.pending_net_usd),
                    gross: formatMoney(voidingRow.gross_commission_usd),
                  }
                )
              : undefined
          }
          contentClassName='sm:max-w-lg'
          footer={
            <div className='flex flex-wrap justify-end gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={voidMutation.isPending || verification.isActive}
                onClick={() => {
                  if (voidMutation.isPending || verification.isActive) return
                  setVoidingRow(null)
                  setVoidReason('')
                }}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                variant='destructive'
                disabled={
                  voidMutation.isPending ||
                  verification.isActive ||
                  voidReason.trim() === ''
                }
                onClick={() => voidMutation.mutate()}
              >
                {t('Confirm void')}
              </Button>
            </div>
          }
        >
          <div className='flex flex-col gap-2'>
            <Label htmlFor={`${fieldId}-void-reason`}>
              {t('Void reason')} *
            </Label>
            <Textarea
              id={`${fieldId}-void-reason`}
              rows={3}
              value={voidReason}
              placeholder={t(
                'Enter the reason for voiding this frozen partner commission'
              )}
              onChange={(event) => setVoidReason(event.target.value)}
            />
          </div>
        </Dialog>
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </SettingsSection>
  )
}
