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
import { CheckCircle2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CopyButton } from '@/components/copy-button'
import { EmptyState } from '@/components/empty-state'
import { ContentSection } from '@/components/layout'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  confirmDomainRemoval,
  domainLabel,
  edgeCertLabel,
  isDomainAddressRemoved,
  isDomainBound,
  isDomainCleanupPending,
} from '@/features/reseller/shared/domain-helpers'
import {
  DomainCleanupRow,
  DomainVerificationBadge,
} from '@/features/reseller/shared/domain-verification-badge'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { formatDomainLastError } from '@/lib/domain-error'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  disableSiteDomain,
  retryDomainAutomation,
  retryResellerEdgeCert,
  siteAdminKeys,
  type AdminSenderDomain,
  type AdminSiteDomain,
} from '../api'
import type { AdminSite } from '../types'
import {
  adminDomainAutomationLabel,
  adminDomainSslLabel,
  adminSenderStatusLabel,
  platformWildcardCertName,
} from './site-detail-labels'

export function SiteDomainsCard(props: {
  site: AdminSite
  siteStatus?: AdminSite['status']
  domains: AdminSiteDomain[]
  senders: AdminSenderDomain[]
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const user = useAuthStore((state) => state.auth.user)
  const canDelete = canAdmin(user, ADTY_PERMISSIONS.SITE_DELETE)
  const siteStatus = props.siteStatus ?? props.site.status
  const isDeleting = siteStatus === 'deleting'
  const [retryingDomainId, setRetryingDomainId] = useState<number | null>(null)
  const [retryingCertName, setRetryingCertName] = useState<string | null>(null)
  const disableDomain = useMutation({
    mutationFn: async (id: number) => {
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
        context: { action: 'domain_disable', target_id: id, reason: '' },
        title: t('Confirm it is you'),
        description: t('Updating site settings requires a fresh verification.'),
      })
      if (!proof?.proof_token) return false
      await disableSiteDomain(id, proof.proof_token)
      return true
    },
    onSuccess: async (completed, id) => {
      if (!completed) return
      await confirmDomainRemoval(
        queryClient,
        siteAdminKeys.site(props.site.id),
        id
      )
      toast.success(t('Saved successfully'))
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (error) => handleServerError(error),
  })
  const retryDomain = useMutation({
    mutationFn: retryDomainAutomation,
    onMutate: (id) => setRetryingDomainId(id),
    onSuccess: () => {
      toast.success(t('Domain check queued'))
    },
    onError: (error) => handleServerError(error),
    onSettled: () => {
      setRetryingDomainId(null)
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
  })
  const retryEdgeCert = useMutation({
    mutationFn: (certName: string) => retryResellerEdgeCert(certName),
    onMutate: (certName) => setRetryingCertName(certName),
    onSuccess: () => {
      toast.success(t('Certificate check queued'))
    },
    onError: (error) => handleServerError(error),
    onSettled: () => {
      setRetryingCertName(null)
      void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
  })

  const cleanup = props.domains.filter(isDomainCleanupPending)
  const domains = props.domains.filter(isDomainBound)
  const defaultHost =
    props.site.host || `${props.site.subdomain}.${props.site.root_domain}`
  const apiHost =
    (props.site.api_host &&
    !isDomainAddressRemoved(props.site.api_host, props.domains)
      ? props.site.api_host
      : domains.find((d) => d.role === 'base_url')?.hostname) ?? ''
  const showSiteAddress = !isDomainAddressRemoved(defaultHost, props.domains)
  const showApiAddress =
    apiHost ||
    (!cleanup.some((d) => d.role === 'base_url') && siteStatus === 'active')
  const defaultSiteDomain =
    domains.find(
      (d) => d.hostname.toLowerCase() === defaultHost.toLowerCase()
    ) ??
    domains.find((d) => d.managed_by === 'platform' && d.role !== 'base_url')
  const defaultApiDomain =
    domains.find((d) => d.hostname.toLowerCase() === apiHost.toLowerCase()) ??
    domains.find((d) => d.managed_by === 'platform' && d.role === 'base_url')

  return (
    <div className='flex flex-col gap-8'>
      {(showSiteAddress || showApiAddress) && (
        <ContentSection
          title={t('Default access URLs')}
          description={t(
            'Primary platform-allocated website and API addresses for this subsite.'
          )}
        >
          <dl className='border-border bg-border grid gap-px overflow-hidden rounded-[14px] border text-sm sm:grid-cols-2'>
            {showSiteAddress && (
              <div className='bg-card flex flex-col gap-1.5 px-5 py-4'>
                <dt className='flex items-center justify-between gap-2'>
                  <span className='text-dim text-[12px] leading-none'>
                    {t('Website address')}
                  </span>
                  {defaultSiteDomain && (
                    <DomainVerificationBadge
                      status={defaultSiteDomain.status}
                      label={domainLabel(t, defaultSiteDomain.status, {
                        preserveUnknown: true,
                      })}
                    />
                  )}
                </dt>
                <dd className='flex items-center justify-between gap-2 font-mono text-xs break-all'>
                  <span>https://{defaultHost}</span>
                  <CopyButton
                    value={`https://${defaultHost}`}
                    size='sm'
                    variant='outline'
                    aria-label={t('Copy link')}
                  />
                </dd>
              </div>
            )}
            {showApiAddress && (
              <div className='bg-card flex flex-col gap-1.5 px-5 py-4'>
                <dt className='flex items-center justify-between gap-2'>
                  <span className='text-dim text-[12px] leading-none'>
                    {t('API address')}
                  </span>
                  {defaultApiDomain && (
                    <DomainVerificationBadge
                      status={defaultApiDomain.status}
                      label={domainLabel(t, defaultApiDomain.status, {
                        preserveUnknown: true,
                      })}
                    />
                  )}
                </dt>
                <dd className='flex items-center justify-between gap-2 text-xs break-all'>
                  {apiHost ? (
                    <>
                      <span className='font-mono'>https://{apiHost}</span>
                      <CopyButton
                        value={`https://${apiHost}`}
                        size='sm'
                        variant='outline'
                        aria-label={t('Copy link')}
                      />
                    </>
                  ) : (
                    <span className='text-muted-foreground'>
                      {t('Configure a custom API domain after opening')}
                    </span>
                  )}
                </dd>
              </div>
            )}
          </dl>
        </ContentSection>
      )}

      <ContentSection title={t('Custom domains')}>
        {domains.length === 0 && cleanup.length === 0 ? (
          <EmptyState className='min-h-20' title={t('No data')} bordered />
        ) : (
          <div className='border-border divide-border bg-card divide-y overflow-hidden rounded-[14px] border'>
            {domains.map((domain) => (
              <div
                key={domain.id}
                className='flex flex-col gap-2 px-5 py-3.5 text-sm'
              >
                <div className='flex flex-wrap items-start justify-between gap-2'>
                  <div className='flex min-w-0 flex-1 flex-wrap items-center gap-2 break-all'>
                    <span className='font-mono text-xs font-medium'>
                      {domain.hostname}
                    </span>
                    <span className='text-dim text-xs'>
                      {domain.role === 'base_url'
                        ? t('API address')
                        : t('Website')}{' '}
                      · {t('SSL')}:{' '}
                      <span
                        className={
                          domain.ssl_status === 'active'
                            ? 'text-success font-medium'
                            : undefined
                        }
                      >
                        {adminDomainSslLabel(domain.ssl_status ?? '', t)}
                      </span>
                    </span>
                  </div>
                  <DomainVerificationBadge
                    status={domain.status}
                    label={domainLabel(t, domain.status, {
                      preserveUnknown: true,
                    })}
                  />
                </div>
                <div className='flex flex-wrap items-end justify-between gap-2'>
                  <div className='min-w-0 flex-1 space-y-1 break-all'>
                    {domain.automation_state && (
                      <p
                        className={cn(
                          'flex items-center gap-1 text-xs',
                          domain.automation_state === 'ready'
                            ? 'text-success font-medium'
                            : 'text-dim'
                        )}
                      >
                        {domain.automation_state === 'ready' && (
                          <CheckCircle2
                            className='size-3.5 shrink-0'
                            aria-hidden='true'
                          />
                        )}
                        <span>
                          {adminDomainAutomationLabel(
                            domain.automation_state,
                            t
                          )}
                        </span>
                      </p>
                    )}
                    {domain.role !== 'base_url' && domain.edge_cert_status && (
                      <div className='text-dim flex flex-wrap items-center gap-1.5 text-xs'>
                        <span>{t('Mainland edge cert')}:</span>
                        <DomainVerificationBadge
                          status={domain.edge_cert_status}
                          label={edgeCertLabel(t, domain.edge_cert_status, {
                            preserveUnknown: true,
                          })}
                        />
                        {(domain.edge_cert_not_after ?? 0) > 0 && (
                          <span>
                            ·{' '}
                            {t('Expires {{date}}', {
                              date: formatTimestampToDate(
                                domain.edge_cert_not_after
                              ),
                            })}
                          </span>
                        )}
                      </div>
                    )}
                    {domain.edge_cert_error && (
                      <p className='text-destructive text-xs'>
                        {formatDomainLastError(domain.edge_cert_error, t)}
                      </p>
                    )}
                    {domain.last_error && (
                      <p className='text-destructive text-xs'>
                        {formatDomainLastError(domain.last_error, t)}
                      </p>
                    )}
                  </div>
                  <div className='flex shrink-0 gap-1.5'>
                    {!isDeleting &&
                      user?.role === ROLE.SUPER_ADMIN &&
                      (domain.status === 'active' ||
                        domain.status === 'pending') &&
                      domain.role !== 'base_url' &&
                      domain.edge_cert_status && (
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          disabled={isDeleting || retryEdgeCert.isPending}
                          onClick={() =>
                            retryEdgeCert.mutate(
                              domain.managed_by === 'platform'
                                ? platformWildcardCertName(domain.hostname)
                                : domain.hostname
                            )
                          }
                        >
                          {retryEdgeCert.isPending &&
                          retryingCertName ===
                            (domain.managed_by === 'platform'
                              ? platformWildcardCertName(domain.hostname)
                              : domain.hostname)
                            ? t('Checking certificate...')
                            : t('Retry edge cert')}
                        </Button>
                      )}
                    {!isDeleting &&
                      user?.role === ROLE.SUPER_ADMIN &&
                      domain.automation_state && (
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          disabled={isDeleting || retryDomain.isPending}
                          onClick={() => retryDomain.mutate(domain.id)}
                        >
                          {retryDomain.isPending &&
                          retryingDomainId === domain.id
                            ? t('Retrying')
                            : t('Retry')}
                        </Button>
                      )}
                    {!isDeleting &&
                      canDelete &&
                      domain.managed_by !== 'platform' && (
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          disabled={isDeleting || disableDomain.isPending}
                          onClick={() => disableDomain.mutate(domain.id)}
                        >
                          {t('Disable')}
                        </Button>
                      )}
                  </div>
                </div>
              </div>
            ))}
            {cleanup.map((domain) => (
              <DomainCleanupRow key={domain.id} domain={domain} />
            ))}
          </div>
        )}
      </ContentSection>

      {props.senders.length > 0 && (
        <ContentSection
          title={t('Sender domain')}
          description={t('Legacy Resend sender domains retained for cleanup.')}
        >
          <div className='border-border divide-border bg-card divide-y overflow-hidden rounded-[14px] border'>
            {props.senders.map((sender) => (
              <div
                key={sender.domain}
                className='flex flex-wrap items-start justify-between gap-2 px-5 py-3.5'
              >
                <div className='min-w-0 flex-1 text-sm break-all'>
                  <span className='font-mono text-xs font-medium'>
                    {sender.domain}
                  </span>
                  {sender.cleanup_error && (
                    <span className='text-destructive mt-0.5 block text-xs'>
                      {t('Cleanup failed')} · {sender.cleanup_error}
                    </span>
                  )}
                  {Boolean(sender.retry_at) && (
                    <span className='text-dim mt-0.5 block text-xs'>
                      {t('Next retry')} ·{' '}
                      {formatTimestampToDate(sender.retry_at ?? 0)}
                    </span>
                  )}
                </div>
                <DomainVerificationBadge
                  status={sender.status}
                  label={adminSenderStatusLabel(sender.status, t)}
                />
              </div>
            ))}
          </div>
        </ContentSection>
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
