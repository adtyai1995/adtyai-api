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
import { Link } from '@tanstack/react-router'
import { isAxiosError } from 'axios'
import { AlertTriangle, ExternalLink, RefreshCw } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CopyButton } from '@/components/copy-button'
import { PageSwitcher } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import { formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import type { VerificationOperation } from '@/lib/secure-verification-types'
import { useAuthStore } from '@/stores/auth-store'

import {
  approvePartnerLead,
  getPartnerLeads,
  getResellerSettings,
  getSiteTiers,
  rejectPartnerLead,
  SITE_ADMIN_PAGE_SIZE,
  siteAdminKeys,
} from '../api'
import type {
  AdminSite,
  ApprovePartnerLeadPayload,
  PartnerLeadItem,
} from '../types'
import { OpenSiteDialog } from './open-site-dialog'

type LeadStatusFilter = 'all' | 'pending' | 'approved' | 'rejected'

const SUBDOMAIN_PATTERN = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const RATE_DECIMAL_PATTERN = /^\d+(\.\d{1,6})?$/

function sameSourceReasonLabel(
  reason: string,
  t: (key: string) => string
): string {
  switch (reason) {
    case 'same_ip':
      return t('Same IP')
    case 'same_device':
      return t('Same device')
    case 'same_email':
      return t('Same email')
    case 'same_contact':
      return t('Same contact')
    default:
      return reason
  }
}

function referrerSourceText(
  lead: PartnerLeadItem,
  t: (key: string) => string
): string {
  if (lead.referrer_site_subdomain) {
    return `${lead.referrer_site_subdomain} (#${lead.referrer_site_id})`
  }
  if (lead.referrer_site_id > 0) {
    return `#${lead.referrer_site_id}`
  }
  if (lead.referral_code) {
    return lead.referral_code
  }
  return t('Direct inquiry')
}

function canonicalRatePercent(raw: string): string {
  const trimmed = raw.trim()
  if (trimmed === '') return ''
  const units = parseUsdUnits(trimmed, {
    allowNegative: false,
    maxDecimals: 6,
    overflow: 'reject',
  })
  return units !== null ? formatUsdUnits(units) : trimmed
}

function LeadStatusBadge(props: { status: PartnerLeadItem['status'] }) {
  const { t } = useTranslation()
  switch (props.status) {
    case 'pending':
      return (
        <Badge
          variant='outline'
          className='border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400'
        >
          {t('Pending review')}
        </Badge>
      )
    case 'approved':
      return (
        <Badge
          variant='outline'
          className='border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
        >
          {t('Approved')}
        </Badge>
      )
    case 'rejected':
      return <Badge variant='destructive'>{t('Rejected')}</Badge>
    default:
      return <Badge variant='secondary'>{props.status}</Badge>
  }
}

/** Root-only partner applications queue: approve & open site or reject with note. */
export function PartnerLeadsPanel(props: {
  onOpened: (site: AdminSite) => void
}) {
  const { t } = useTranslation()
  const fieldId = useId()
  const queryClient = useQueryClient()
  const [status, setStatus] = useState<LeadStatusFilter>('all')
  const [page, setPage] = useState(1)
  const [openingLead, setOpeningLead] = useState<PartnerLeadItem | null>(null)
  const [approvingLead, setApprovingLead] = useState<PartnerLeadItem | null>(
    null
  )
  const [approveSubdomain, setApproveSubdomain] = useState('')
  const [approveRootDomain, setApproveRootDomain] = useState('')
  const [approveTierCode, setApproveTierCode] = useState('')
  const [approveTierMode, setApproveTierMode] = useState<'auto' | 'manual'>(
    'auto'
  )
  const [approveReferrerRate, setApproveReferrerRate] = useState('')
  const [approveSkipReferrer, setApproveSkipReferrer] = useState(false)
  const [approveInitialMargin, setApproveInitialMargin] = useState('')
  const [approveReviewNote, setApproveReviewNote] = useState('')
  const approveIntentRef = useRef<{ payload: string; key: string } | null>(null)
  const [rejectingLead, setRejectingLead] = useState<PartnerLeadItem | null>(
    null
  )
  const [reviewNote, setReviewNote] = useState('')

  const isRoot =
    useAuthStore((state) => state.auth.user?.role) === ROLE.SUPER_ADMIN

  const settingsQuery = useAuthQuery({
    queryKey: siteAdminKeys.settings,
    queryFn: getResellerSettings,
    enabled: isRoot,
  })

  const tiersQuery = useAuthQuery({
    queryKey: siteAdminKeys.list('tiers', {}),
    queryFn: getSiteTiers,
    enabled: isRoot && approvingLead !== null,
  })
  const enabledTiers = (tiersQuery.data ?? []).filter(
    (item) => item.enabled && item.cost_factor
  )

  const roots = settingsQuery.data?.root_domains ?? []
  const automationOn = settingsQuery.data?.domain_automation_enabled === true
  const managedRoot = settingsQuery.data?.aliyun_domain?.trim() ?? ''
  const effectiveApproveRoot = automationOn
    ? managedRoot || roots[0] || ''
    : approveRootDomain || roots[0] || ''

  const resetApproveDialog = () => {
    setApprovingLead(null)
    setApproveSubdomain('')
    setApproveRootDomain('')
    setApproveTierCode('')
    setApproveTierMode('auto')
    setApproveReferrerRate('')
    setApproveSkipReferrer(false)
    setApproveInitialMargin('')
    setApproveReviewNote('')
    approveIntentRef.current = null
  }

  const startApproveLead = (lead: PartnerLeadItem) => {
    if (!lead.has_registration_info) {
      setOpeningLead(lead)
      return
    }
    setApprovingLead(lead)
    setApproveSubdomain(lead.desired_subdomain ?? '')
    setApproveRootDomain(roots[0] ?? '')
    setApproveTierCode('')
    setApproveTierMode('auto')
    setApproveReferrerRate('')
    setApproveSkipReferrer(false)
    setApproveInitialMargin('')
    setApproveReviewNote('')
    approveIntentRef.current = null
  }

  const normalizedApproveSub = approveSubdomain.trim().toLowerCase()
  const approveSubdomainError =
    normalizedApproveSub !== '' &&
    (!SUBDOMAIN_PATTERN.test(normalizedApproveSub) ||
      normalizedApproveSub.startsWith('xn--'))
      ? t(
          'The subdomain may only contain lowercase letters, digits and hyphens, and cannot start or end with a hyphen'
        )
      : ''

  const effectiveSkipReferrer = Boolean(
    approvingLead && approvingLead.referrer_site_id > 0 && approveSkipReferrer
  )
  const trimmedApproveRate = effectiveSkipReferrer
    ? ''
    : approveReferrerRate.trim()
  let approveRateError = ''
  if (trimmedApproveRate !== '') {
    const parsedRate = Number(trimmedApproveRate)
    if (
      !RATE_DECIMAL_PATTERN.test(trimmedApproveRate) ||
      !Number.isFinite(parsedRate) ||
      parsedRate < 0 ||
      parsedRate > 50
    ) {
      approveRateError = t('Partner referral rate must be between 0% and 50%')
    }
  }

  const trimmedApproveMargin = approveInitialMargin.trim()
  const parsedApproveMarginUnits =
    trimmedApproveMargin === ''
      ? null
      : parseUsdUnits(trimmedApproveMargin, {
          allowNegative: false,
          maxDecimals: 8,
          overflow: 'reject',
        })
  const approveMarginError =
    trimmedApproveMargin !== '' &&
    (parsedApproveMarginUnits === null || parsedApproveMarginUnits <= 0n)
      ? t('Enter a positive USD amount')
      : ''

  const query = useAuthQuery({
    queryKey: siteAdminKeys.list('partner-leads', { status, page }),
    queryFn: () =>
      getPartnerLeads({
        status: status === 'all' ? undefined : status,
        page,
        page_size: SITE_ADMIN_PAGE_SIZE,
      }),
    enabled: isRoot,
  })

  const verification = useSecureVerification()

  const approveMutation = useMutation({
    mutationFn: async () => {
      if (!approvingLead) {
        throw new Error(t('Invalid parameters'))
      }
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const payload: ApprovePartnerLeadPayload = {}
      const hadDesiredSubdomain = Boolean(
        (approvingLead.desired_subdomain ?? '').trim()
      )
      if (normalizedApproveSub !== '') {
        payload.subdomain = normalizedApproveSub
      } else if (hadDesiredSubdomain) {
        payload.clear_subdomain = true
      }
      const normalizedApproveRoot = effectiveApproveRoot.trim().toLowerCase()
      if (!automationOn && normalizedApproveRoot !== '') {
        payload.root_domain = normalizedApproveRoot
      }
      const trimmedTierCode = approveTierCode.trim()
      if (trimmedTierCode !== '') {
        payload.tier_code = trimmedTierCode
        payload.tier_mode = approveTierMode
      }
      if (effectiveSkipReferrer) {
        payload.skip_referrer = true
      } else if (trimmedApproveRate !== '') {
        payload.referrer_rate = canonicalRatePercent(trimmedApproveRate)
      }
      if (parsedApproveMarginUnits !== null && parsedApproveMarginUnits > 0n) {
        payload.initial_margin_usd = formatUsdUnits(parsedApproveMarginUnits)
      }
      if (approveReviewNote.trim() !== '') {
        payload.review_note = approveReviewNote.trim()
      }
      const serialized = JSON.stringify({
        lead_id: approvingLead.id,
        ...payload,
      })
      if (approveIntentRef.current?.payload !== serialized) {
        approveIntentRef.current = {
          payload: serialized,
          key: createIdempotencyKey('lead-approve'),
        }
      }
      const idempotencyKey = approveIntentRef.current.key
      const verificationContext: Extract<
        VerificationOperation,
        { scope: 'adty.admin.partner_lead_approve' }
      >['context'] = {
        lead_id: approvingLead.id,
        idempotency_key: idempotencyKey,
      }
      if (payload.subdomain) {
        verificationContext.subdomain = payload.subdomain
      }
      if (payload.clear_subdomain) {
        verificationContext.clear_subdomain = true
      }
      if (payload.root_domain) {
        verificationContext.root_domain = payload.root_domain
      }
      if (payload.tier_code) {
        verificationContext.tier_code = payload.tier_code
      }
      if (payload.tier_mode) {
        verificationContext.tier_mode = payload.tier_mode
      }
      if (payload.cost_factor) {
        verificationContext.cost_factor = payload.cost_factor
      }
      if (payload.referrer_rate) {
        verificationContext.referrer_rate = payload.referrer_rate
      }
      if (payload.skip_referrer) {
        verificationContext.skip_referrer = true
      }
      if (payload.initial_margin_usd) {
        verificationContext.initial_margin_usd = payload.initial_margin_usd
      }
      if (payload.margin_reason) {
        verificationContext.margin_reason = payload.margin_reason
      }
      if (payload.review_note) {
        verificationContext.review_note = payload.review_note
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.partner_lead_approve',
        context: verificationContext,
        title: t('Confirm it is you'),
        description: t(
          'Approving a partner application and opening the site requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return approvePartnerLead(
        approvingLead.id,
        payload,
        idempotencyKey,
        proof.proof_token
      )
    },
    onSuccess: (site) => {
      if (!site) return
      resetApproveDialog()
      toast.success(t('Site opened'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      void invalidateSidebarBadges(queryClient)
      props.onOpened(site)
    },
    onError: (err) => {
      if (isAxiosError(err) && err.response?.status === 409) {
        approveIntentRef.current = null
      }
      handleServerError(err)
    },
  })

  const rejectMutation = useMutation({
    mutationFn: async () => {
      if (!rejectingLead) {
        throw new Error(t('Invalid parameters'))
      }
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: {
          action: 'partner_lead_reject',
          target_id: rejectingLead.id,
        },
        title: t('Confirm it is you'),
        description: t(
          'Rejecting a partner application requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return rejectPartnerLead(
        rejectingLead.id,
        reviewNote.trim(),
        proof.proof_token
      )
    },
    onSuccess: (updated) => {
      if (!updated) return
      setRejectingLead(null)
      setReviewNote('')
      toast.success(t('Partner application rejected'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (err) => handleServerError(err),
  })

  const rows = query.data?.items ?? []

  if (query.isError && !query.data) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }
  if (query.isPending) {
    return <LoadingState />
  }

  return (
    <div className='flex flex-col gap-5'>
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}

      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex flex-wrap items-center gap-2'>
          <NativeSelect
            aria-label={t('Status')}
            value={status}
            onChange={(event) => {
              setStatus(event.target.value as LeadStatusFilter)
              setPage(1)
            }}
          >
            <NativeSelectOption value='all'>
              {t('All statuses')}
            </NativeSelectOption>
            <NativeSelectOption value='pending'>
              {t('Pending review')}
            </NativeSelectOption>
            <NativeSelectOption value='approved'>
              {t('Approved')}
            </NativeSelectOption>
            <NativeSelectOption value='rejected'>
              {t('Rejected')}
            </NativeSelectOption>
          </NativeSelect>
        </div>
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw className='size-3.5' aria-hidden />
          {t('Refresh')}
        </Button>
      </div>

      <div className='border-border bg-card w-full min-w-0 overflow-x-auto overflow-y-hidden rounded-[14px] border'>
        <Table
          withContainer={false}
          className='min-w-[960px] text-[13px] [&_td]:px-2.5 [&_th]:px-2.5'
          aria-label={t('Partner applications')}
        >
          <TableHeader>
            <TableRow>
              <TableHead className='w-16'>{t('ID')}</TableHead>
              <TableHead>{t('Applicant & Contact')}</TableHead>
              <TableHead>{t('Desired site & note')}</TableHead>
              <TableHead>{t('Referrer source')}</TableHead>
              <TableHead>{t('Status')}</TableHead>
              <TableHead>{t('Submitted')}</TableHead>
              <TableHead className='text-right'>{t('Actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.length === 0 ? (
              <TableRow>
                <TableCell colSpan={7}>
                  <EmptyState
                    className='min-h-32'
                    title={t('No partner applications yet')}
                  />
                </TableCell>
              </TableRow>
            ) : (
              rows.map((lead) => {
                const sameSourceReasons = Array.isArray(
                  lead.same_source_reasons
                )
                  ? lead.same_source_reasons
                  : []
                const hasSiteOrNote = Boolean(
                  lead.desired_site_name ||
                  lead.desired_subdomain ||
                  lead.estimated_volume ||
                  lead.note
                )
                return (
                  <TableRow key={lead.id} className='hover:bg-muted/40'>
                    <TableCell className='font-mono text-xs tabular-nums'>
                      #{lead.id}
                    </TableCell>
                    <TableCell className='whitespace-normal'>
                      <div className='flex flex-col gap-1'>
                        <div className='flex flex-wrap items-center gap-1.5'>
                          <span className='font-medium'>
                            {lead.contact_name}
                          </span>
                          {lead.contact_channel && (
                            <Badge variant='secondary' className='text-[11px]'>
                              {lead.contact_channel}
                            </Badge>
                          )}
                        </div>
                        <div className='text-muted-foreground flex items-center gap-1 font-mono text-xs break-all'>
                          <span>{lead.contact_value}</span>
                          {lead.contact_value && (
                            <CopyButton
                              value={lead.contact_value}
                              size='icon'
                              variant='ghost'
                              className='size-6 shrink-0'
                              aria-label={t('Copy contact')}
                            />
                          )}
                        </div>
                        {lead.owner_username && (
                          <div className='flex flex-wrap items-center gap-1.5 text-xs'>
                            <span className='text-muted-foreground'>
                              {t('Owner username')}:
                            </span>
                            <code className='font-mono font-medium'>
                              {lead.owner_username}
                            </code>
                          </div>
                        )}
                        {lead.owner_email && (
                          <div className='text-muted-foreground flex items-center gap-1 font-mono text-xs break-all'>
                            <span>{lead.owner_email}</span>
                            <CopyButton
                              value={lead.owner_email}
                              size='icon'
                              variant='ghost'
                              className='size-6 shrink-0'
                              aria-label={t('Copy email')}
                            />
                          </div>
                        )}
                      </div>
                    </TableCell>
                    <TableCell className='max-w-xs whitespace-normal'>
                      <div className='flex flex-col gap-1 text-xs'>
                        {(lead.desired_site_name || lead.desired_subdomain) && (
                          <div className='flex flex-wrap items-center gap-1.5'>
                            {lead.desired_site_name && (
                              <span className='font-medium'>
                                {lead.desired_site_name}
                              </span>
                            )}
                            {lead.desired_subdomain && (
                              <Badge
                                variant='outline'
                                className='font-mono text-[11px]'
                              >
                                {lead.desired_subdomain}
                              </Badge>
                            )}
                          </div>
                        )}
                        {lead.estimated_volume && (
                          <span className='font-medium'>
                            {lead.estimated_volume}
                          </span>
                        )}
                        {lead.note && (
                          <span className='text-muted-foreground line-clamp-3 break-words'>
                            {lead.note}
                          </span>
                        )}
                        {!hasSiteOrNote && (
                          <span className='text-muted-foreground'>—</span>
                        )}
                      </div>
                    </TableCell>
                    <TableCell className='whitespace-normal'>
                      <div className='flex flex-col gap-1.5'>
                        {lead.referrer_site_id > 0 || lead.referral_code ? (
                          <div className='flex flex-col gap-1'>
                            <span className='text-xs font-medium'>
                              {referrerSourceText(lead, t)}
                            </span>
                            {lead.referrer_site_name && (
                              <span className='text-muted-foreground text-[11px]'>
                                {lead.referrer_site_name}
                              </span>
                            )}
                            {lead.referral_code && (
                              <span className='text-muted-foreground font-mono text-[11px]'>
                                {lead.referral_code}
                              </span>
                            )}
                          </div>
                        ) : (
                          <span className='text-muted-foreground text-xs'>
                            {t('Direct inquiry')}
                          </span>
                        )}
                        {lead.same_source_risk && (
                          <div className='flex flex-col gap-1'>
                            <Badge
                              variant='destructive'
                              className='w-fit text-[11px]'
                            >
                              {t('Suspected self-referral')}
                            </Badge>
                            {sameSourceReasons.length > 0 && (
                              <div className='flex flex-wrap gap-1'>
                                {sameSourceReasons.map((reason) => (
                                  <Badge
                                    key={reason}
                                    variant='outline'
                                    className='border-destructive/40 bg-destructive/10 text-destructive text-[11px]'
                                  >
                                    {sameSourceReasonLabel(reason, t)}
                                  </Badge>
                                ))}
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    </TableCell>
                    <TableCell>
                      <LeadStatusBadge status={lead.status} />
                    </TableCell>
                    <TableCell className='text-xs tabular-nums'>
                      {lead.created_at > 0
                        ? formatTimestamp(lead.created_at)
                        : '—'}
                    </TableCell>
                    <TableCell className='text-right whitespace-normal'>
                      {lead.status === 'pending' && (
                        <div className='flex flex-wrap items-center justify-end gap-1.5'>
                          <Button
                            type='button'
                            size='sm'
                            variant='brand'
                            className='h-7 px-2.5 text-xs'
                            onClick={() => startApproveLead(lead)}
                          >
                            {t('Approve & Open Site')}
                          </Button>
                          <Button
                            type='button'
                            size='sm'
                            variant='outline'
                            className='text-destructive hover:text-destructive h-7 px-2.5 text-xs'
                            onClick={() => {
                              setReviewNote('')
                              setRejectingLead(lead)
                            }}
                          >
                            {t('Reject')}
                          </Button>
                        </div>
                      )}
                      {lead.status === 'approved' &&
                        lead.opened_site_id > 0 && (
                          <div className='flex justify-end'>
                            <Button
                              variant='outline'
                              size='sm'
                              className='h-7 gap-1 px-2 font-mono text-xs'
                              render={
                                <Link
                                  to='/site-admin/sites/$siteId'
                                  params={{
                                    siteId: String(lead.opened_site_id),
                                  }}
                                />
                              }
                            >
                              <span>
                                {lead.opened_site_subdomain
                                  ? `${lead.opened_site_subdomain} (#${lead.opened_site_id})`
                                  : `#${lead.opened_site_id}`}
                              </span>
                              <ExternalLink className='size-3' aria-hidden />
                            </Button>
                          </div>
                        )}
                      {lead.status === 'rejected' && (
                        <div className='text-muted-foreground ml-auto max-w-xs text-right text-xs break-words'>
                          {lead.review_note || '—'}
                        </div>
                      )}
                    </TableCell>
                  </TableRow>
                )
              })
            )}
          </TableBody>
        </Table>
      </div>

      <PageSwitcher
        page={page}
        total={query.data?.total ?? 0}
        pageSize={SITE_ADMIN_PAGE_SIZE}
        onPageChange={setPage}
      />

      <OpenSiteDialog
        open={openingLead !== null}
        settings={settingsQuery.data}
        initialLead={openingLead}
        onOpenChange={(open) => {
          if (!open) setOpeningLead(null)
        }}
        onOpened={props.onOpened}
        onViewSite={props.onOpened}
      />

      <Dialog
        open={approvingLead !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !approveMutation.isPending && !verification.isActive) {
            resetApproveDialog()
          }
        }}
        title={t('Approve & open site for application #{{id}}', {
          id: approvingLead?.id ?? 0,
        })}
        description={t(
          'Provisions the subsite and dedicated owner account automatically using the credentials submitted by the applicant.'
        )}
        contentClassName='sm:max-w-xl'
        footer={
          <div className='flex flex-wrap justify-end gap-2'>
            <Button
              type='button'
              variant='outline'
              disabled={approveMutation.isPending || verification.isActive}
              onClick={resetApproveDialog}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              variant='brand'
              form={`${fieldId}-approve-form`}
              disabled={
                approveMutation.isPending ||
                verification.isActive ||
                approveSubdomainError !== '' ||
                approveRateError !== '' ||
                approveMarginError !== ''
              }
            >
              {t('Confirm and open site')}
            </Button>
          </div>
        }
      >
        {approvingLead && (
          <form
            id={`${fieldId}-approve-form`}
            className='flex flex-col gap-4'
            onSubmit={(event) => {
              event.preventDefault()
              if (
                approveMutation.isPending ||
                verification.isActive ||
                approveSubdomainError !== '' ||
                approveRateError !== '' ||
                approveMarginError !== ''
              ) {
                return
              }
              approveMutation.mutate()
            }}
          >
            {approvingLead.same_source_risk && (
              <Alert variant='destructive'>
                <AlertTriangle className='size-4' aria-hidden />
                <AlertTitle>{t('Suspected self-referral')}</AlertTitle>
                <AlertDescription className='flex flex-wrap items-center gap-1.5 text-xs'>
                  <span>
                    {t(
                      'This application shares signals with the referring site owner:'
                    )}
                  </span>
                  {(approvingLead.same_source_reasons ?? []).map((reason) => (
                    <Badge
                      key={reason}
                      variant='outline'
                      className='border-destructive/40 bg-destructive/10 text-destructive text-[11px]'
                    >
                      {sameSourceReasonLabel(reason, t)}
                    </Badge>
                  ))}
                </AlertDescription>
              </Alert>
            )}

            <dl className='bg-muted/40 border-border grid gap-3 rounded-lg border p-3.5 text-xs sm:grid-cols-2'>
              <div className='flex flex-col gap-0.5'>
                <dt className='text-muted-foreground'>{t('Owner username')}</dt>
                <dd className='font-mono font-medium'>
                  {approvingLead.owner_username || '—'}
                </dd>
              </div>
              <div className='flex flex-col gap-0.5'>
                <dt className='text-muted-foreground'>{t('Owner email')}</dt>
                <dd className='font-mono break-all'>
                  {approvingLead.owner_email || '—'}
                </dd>
              </div>
              {approvingLead.owner_display_name && (
                <div className='flex flex-col gap-0.5'>
                  <dt className='text-muted-foreground'>{t('Display name')}</dt>
                  <dd className='font-medium'>
                    {approvingLead.owner_display_name}
                  </dd>
                </div>
              )}
              {approvingLead.desired_site_name && (
                <div className='flex flex-col gap-0.5'>
                  <dt className='text-muted-foreground'>
                    {t('Desired site name')}
                  </dt>
                  <dd className='font-medium'>
                    {approvingLead.desired_site_name}
                  </dd>
                </div>
              )}
              <div className='flex flex-col gap-0.5'>
                <dt className='text-muted-foreground'>{t('Contact')}</dt>
                <dd className='break-all'>
                  {approvingLead.contact_name} ({approvingLead.contact_channel}:{' '}
                  {approvingLead.contact_value})
                </dd>
              </div>
              <div className='flex flex-col gap-0.5'>
                <dt className='text-muted-foreground'>
                  {t('Referrer source')}
                </dt>
                <dd className='font-medium'>
                  {referrerSourceText(approvingLead, t)}
                </dd>
              </div>
            </dl>

            {approvingLead.referrer_site_id > 0 && (
              <div className='flex items-start gap-2.5'>
                <Checkbox
                  id={`${fieldId}-approve-skip-referrer`}
                  checked={approveSkipReferrer}
                  onCheckedChange={(checked) =>
                    setApproveSkipReferrer(checked === true)
                  }
                />
                <Label
                  htmlFor={`${fieldId}-approve-skip-referrer`}
                  className='text-sm leading-snug font-normal'
                >
                  {t(
                    'Skip binding referrer site (open without partner referral)'
                  )}
                </Label>
              </div>
            )}

            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='flex flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-approve-subdomain`}>
                  {t('Subdomain')}
                </Label>
                <Input
                  id={`${fieldId}-approve-subdomain`}
                  value={approveSubdomain}
                  placeholder={t('Leave blank to auto-generate')}
                  autoComplete='off'
                  aria-invalid={approveSubdomainError !== ''}
                  onChange={(event) => setApproveSubdomain(event.target.value)}
                />
                {approveSubdomainError ? (
                  <p className='text-destructive text-xs'>
                    {approveSubdomainError}
                  </p>
                ) : (
                  effectiveApproveRoot && (
                    <p className='text-muted-foreground font-mono text-xs'>
                      {normalizedApproveSub || 's********'}.
                      {effectiveApproveRoot}
                    </p>
                  )
                )}
              </div>

              {!automationOn && roots.length > 1 && (
                <div className='flex flex-col gap-1.5'>
                  <Label htmlFor={`${fieldId}-approve-root-domain`}>
                    {t('Root domain')}
                  </Label>
                  <NativeSelect
                    id={`${fieldId}-approve-root-domain`}
                    value={effectiveApproveRoot}
                    onChange={(event) =>
                      setApproveRootDomain(event.target.value)
                    }
                  >
                    {roots.map((root) => (
                      <NativeSelectOption key={root} value={root}>
                        {root}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </div>
              )}

              <div className='flex flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-approve-tier`}>
                  {t('Initial site level')}
                </Label>
                <NativeSelect
                  id={`${fieldId}-approve-tier`}
                  value={approveTierCode}
                  onChange={(event) => {
                    const nextCode = event.target.value
                    setApproveTierCode(nextCode)
                    if (nextCode === '') {
                      setApproveTierMode('auto')
                    }
                  }}
                >
                  <NativeSelectOption value=''>
                    {t('Auto (default starter tier)')}
                  </NativeSelectOption>
                  {enabledTiers.map((tier) => (
                    <NativeSelectOption key={tier.code} value={tier.code}>
                      {tier.name} ({tier.code})
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>

              <div className='flex flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-approve-tier-mode`}>
                  {t('Level mode')}
                </Label>
                <NativeSelect
                  id={`${fieldId}-approve-tier-mode`}
                  value={approveTierMode}
                  disabled={approveTierCode === ''}
                  onChange={(event) =>
                    setApproveTierMode(event.target.value as 'auto' | 'manual')
                  }
                >
                  <NativeSelectOption value='auto'>
                    {t('Automatic')}
                  </NativeSelectOption>
                  <NativeSelectOption value='manual'>
                    {t('Pinned (manual)')}
                  </NativeSelectOption>
                </NativeSelect>
              </div>

              <div className='flex flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-approve-referrer-rate`}>
                  {t('Partner referral rate override (%)')}
                </Label>
                <Input
                  id={`${fieldId}-approve-referrer-rate`}
                  type='number'
                  min={0}
                  max={50}
                  step='any'
                  inputMode='decimal'
                  value={approveReferrerRate}
                  placeholder={t('Follow site level / global default')}
                  aria-invalid={approveRateError !== ''}
                  disabled={
                    effectiveSkipReferrer ||
                    (approvingLead.referrer_site_id <= 0 &&
                      !approvingLead.referral_code)
                  }
                  onChange={(event) =>
                    setApproveReferrerRate(event.target.value)
                  }
                />
                {approveRateError ? (
                  <p className='text-destructive text-xs'>{approveRateError}</p>
                ) : (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Optional (0–50%). Leave blank to follow the site level or global default.'
                    )}
                  </p>
                )}
              </div>

              <div className='flex flex-col gap-1.5'>
                <Label htmlFor={`${fieldId}-approve-initial-margin`}>
                  {t('Initial margin credit (USD, optional)')}
                </Label>
                <Input
                  id={`${fieldId}-approve-initial-margin`}
                  value={approveInitialMargin}
                  inputMode='decimal'
                  autoComplete='off'
                  placeholder='0'
                  aria-invalid={approveMarginError !== ''}
                  onChange={(event) =>
                    setApproveInitialMargin(event.target.value)
                  }
                />
                {approveMarginError && (
                  <p className='text-destructive text-xs'>
                    {approveMarginError}
                  </p>
                )}
              </div>
            </div>

            <div className='flex flex-col gap-1.5'>
              <Label htmlFor={`${fieldId}-approve-review-note`}>
                {t('Review note (optional)')}
              </Label>
              <Textarea
                id={`${fieldId}-approve-review-note`}
                rows={2}
                value={approveReviewNote}
                maxLength={1000}
                placeholder={t(
                  'Optional review note recorded on this application'
                )}
                onChange={(event) => setApproveReviewNote(event.target.value)}
              />
            </div>
          </form>
        )}
      </Dialog>

      <Dialog
        open={rejectingLead !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && !rejectMutation.isPending && !verification.isActive) {
            setRejectingLead(null)
            setReviewNote('')
          }
        }}
        title={t('Reject partner application #{{id}}', {
          id: rejectingLead?.id ?? 0,
        })}
        description={
          rejectingLead
            ? t('Applicant: {{name}} ({{channel}}: {{value}})', {
                name: rejectingLead.contact_name,
                channel: rejectingLead.contact_channel,
                value: rejectingLead.contact_value,
              })
            : undefined
        }
        contentClassName='sm:max-w-lg'
        footer={
          <div className='flex flex-wrap justify-end gap-2'>
            <Button
              type='button'
              variant='outline'
              disabled={rejectMutation.isPending}
              onClick={() => {
                setRejectingLead(null)
                setReviewNote('')
              }}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              variant='destructive'
              disabled={rejectMutation.isPending}
              onClick={() => rejectMutation.mutate()}
            >
              {t('Confirm reject')}
            </Button>
          </div>
        }
      >
        <div className='flex flex-col gap-2'>
          <Label htmlFor={`${fieldId}-reject-note`}>
            {t('Review note (optional)')}
          </Label>
          <Textarea
            id={`${fieldId}-reject-note`}
            rows={3}
            value={reviewNote}
            maxLength={1000}
            placeholder={t('Optional reason for rejecting this application')}
            onChange={(event) => setReviewNote(event.target.value)}
          />
          <p className='text-muted-foreground text-xs'>
            {t(
              'This note will be included in the rejection email sent to the applicant.'
            )}
          </p>
        </div>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
