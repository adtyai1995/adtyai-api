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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  confirmDomainRemoval,
  domainLabel,
  domainVariant,
  isDomainAddressRemoved,
  isDomainBound,
  isDomainCleanupPending,
  normalizeDisplayUrl,
} from '@/features/reseller/shared/domain-helpers'
import {
  DomainCleanupRow,
  DomainVerificationBadge,
} from '@/features/reseller/shared/domain-verification-badge'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { formatDomainLastError } from '@/lib/domain-error'
import { handleServerError } from '@/lib/handle-server-error'

import {
  addDomain,
  addDomainPair,
  checkDomainNow,
  removeDomain,
  siteOwnerKeys,
} from '../api'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import type { OwnerSite, SiteDomainRole } from '../types'
import { useOwnerVerification } from './owner-verification-context'
import { SiteDomainItem } from './site-settings-domain-item'

export function SiteDomainsCard(props: { site: OwnerSite }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const ownerVerification = useOwnerVerification()
  const [siteHostname, setSiteHostname] = useState('')
  const [apiHostname, setApiHostname] = useState('')
  useDraftNavigation(siteHostname !== '' || apiHostname !== '')
  const [deletingId, setDeletingId] = useState<number | null>(null)
  const [checkingTarget, setCheckingTarget] = useState<{
    id: number
    mode: 'dns' | 'edge_cert'
  } | null>(null)
  const [expandedEdgeIds, setExpandedEdgeIds] = useState<
    Record<number, boolean>
  >({})

  const allDomains = props.site.domains ?? []
  const cleanup = allDomains.filter(isDomainCleanupPending)
  const domains = allDomains.filter(isDomainBound)
  const platformSiteDomain = domains.find(
    (d) => d.managed_by === 'platform' && d.role === 'site'
  )
  const platformApiDomain = domains.find(
    (d) => d.managed_by === 'platform' && d.role === 'base_url'
  )
  const customDomains = domains.filter((d) => d.managed_by !== 'platform')
  const deleting = customDomains.find((d) => d.id === deletingId)
  const canBind = !cleanup.some((d) => d.managed_by !== 'platform')
  const customSiteDomain = customDomains.find((d) => d.role === 'site')
  const customApiDomain = customDomains.find((d) => d.role === 'base_url')
  const bothEmpty = !customSiteDomain && !customApiDomain
  const bothConfigured = Boolean(customSiteDomain && customApiDomain)
  let missingRole: SiteDomainRole | null = null
  if (customSiteDomain && !customApiDomain) {
    missingRole = 'base_url'
  } else if (!customSiteDomain && customApiDomain) {
    missingRole = 'site'
  }

  const normalizedSite = siteHostname.trim().toLowerCase()
  const normalizedApi = apiHostname.trim().toLowerCase()
  const pairDuplicate =
    bothEmpty &&
    normalizedSite !== '' &&
    normalizedApi !== '' &&
    normalizedSite === normalizedApi

  const addPair = useMutation({
    mutationFn: () => addDomainPair(siteHostname.trim(), apiHostname.trim()),
    onSuccess: () => {
      toast.success(t('Saved successfully'))
      setSiteHostname('')
      setApiHostname('')
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
    onError: (error) => handleServerError(error),
  })
  const addSingleMissing = useMutation({
    mutationFn: (input: { hostname: string; role: SiteDomainRole }) =>
      addDomain(input.hostname, input.role),
    onSuccess: () => {
      toast.success(t('Saved successfully'))
      setSiteHostname('')
      setApiHostname('')
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
    onError: (error) => handleServerError(error),
  })
  const remove = useVerifiedOwnerMutation<number>({
    action: 'domain.delete',
    target: (id) => id,
    run: async (id, proof) => {
      await removeDomain(id, proof)
      await confirmDomainRemoval(queryClient, siteOwnerKeys.site, id)
    },
    onSuccess: () => setDeletingId(null),
  })
  const checkNow = useMutation({
    mutationFn: (input: { id: number; mode: 'dns' | 'edge_cert' }) =>
      checkDomainNow(input.id, input.mode),
    onMutate: (input) => setCheckingTarget(input),
    onSuccess: (updated, input) => {
      const site = setAuthQueryData<OwnerSite>(
        queryClient,
        siteOwnerKeys.site,
        (prev) =>
          prev
            ? {
                ...prev,
                domains: (prev.domains ?? []).map((item) =>
                  item.id === updated.id && isDomainBound(item)
                    ? { ...item, ...updated }
                    : item
                ),
              }
            : prev
      )
      const domain = (site ?? props.site).domains?.find(
        (d) => d.id === updated.id
      )
      if (!domain || !isDomainBound(domain) || !isDomainBound(updated)) return
      if (input.mode === 'edge_cert') {
        if (updated.edge_cert_status === 'ready') {
          toast.success(
            t('Edge certificate is ready. You can now configure Step 2.')
          )
        } else if (updated.edge_cert_error) {
          toast.error(formatDomainLastError(updated.edge_cert_error, t))
        } else if (updated.edge_cert_status === 'issuing') {
          toast.success(
            t('Edge certificate is issuing; please check again shortly')
          )
        } else {
          toast.error(t('ACME verification CNAME is not detected yet'))
        }
        return
      }
      if (updated.status === 'active') {
        toast.success(t('Domain DNS verified and active'))
      } else if (updated.last_error) {
        toast.error(formatDomainLastError(updated.last_error, t))
      } else if (updated.automation_state === 'validating') {
        toast.success(
          t('DNS ownership verified; waiting for SSL certificate issuance')
        )
      } else {
        toast.success(t('DNS check completed'))
      }
    },
    onError: (error) => handleServerError(error),
    onSettled: () => {
      setCheckingTarget(null)
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
  })

  const platformSiteUrl = normalizeDisplayUrl(
    props.site.base_url || props.site.host
  )
  const platformApiUrl = normalizeDisplayUrl(props.site.api_base_url)
  const showSiteAddress = !isDomainAddressRemoved(platformSiteUrl, allDomains)
  const showApiAddress =
    platformApiUrl && !isDomainAddressRemoved(platformApiUrl, allDomains)
  const mainlandTarget = (props.site.domain_mainland_target ?? '').trim()
  const acmeSuffix = (props.site.edge_acme_alias_suffix ?? '').trim()
  const edgeMainlandEnabled = Boolean(props.site.edge_mainland_enabled)
  const closing = props.site.status === 'closing'
  const toggleEdgePanel = (id: number) =>
    setExpandedEdgeIds((prev) => ({ ...prev, [id]: !prev[id] }))

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Custom domains')}</CardTitle>
      </CardHeader>
      <CardContent className='grid gap-4'>
        {(showSiteAddress || showApiAddress) && (
          <div className='bg-muted/30 grid gap-3 rounded-lg border p-3 sm:grid-cols-2'>
            {showSiteAddress && (
              <div className='space-y-1'>
                <div className='flex items-center justify-between gap-2'>
                  <p className='text-muted-foreground text-xs font-medium'>
                    {t('Platform site address')}
                  </p>
                  {platformSiteDomain && (
                    <DomainVerificationBadge
                      variant={domainVariant(platformSiteDomain.status)}
                      label={domainLabel(t, platformSiteDomain.status)}
                    />
                  )}
                </div>
                <div className='flex items-center gap-1.5'>
                  <span className='truncate font-mono text-sm'>
                    {platformSiteUrl}
                  </span>
                  {platformSiteUrl && <CopyButton value={platformSiteUrl} />}
                </div>
              </div>
            )}
            {showApiAddress && (
              <div className='space-y-1'>
                <div className='flex items-center justify-between gap-2'>
                  <p className='text-muted-foreground text-xs font-medium'>
                    {t('Platform API address')}
                  </p>
                  {platformApiDomain && (
                    <DomainVerificationBadge
                      variant={domainVariant(platformApiDomain.status)}
                      label={domainLabel(t, platformApiDomain.status)}
                    />
                  )}
                </div>
                <div className='flex items-center gap-1.5'>
                  <span className='truncate font-mono text-sm'>
                    {platformApiUrl}
                  </span>
                  <CopyButton value={platformApiUrl} />
                </div>
              </div>
            )}
          </div>
        )}

        {cleanup.map((domain) => (
          <div className='rounded-lg border' key={domain.id}>
            <DomainCleanupRow domain={domain} />
          </div>
        ))}
        {!props.site.custom_domain_enabled ? (
          <p className='text-muted-foreground text-sm'>
            {t('Custom domains are not available yet.')}
          </p>
        ) : (
          <>
            {customDomains.length > 0 && (
              <div className='grid gap-2.5'>
                {customDomains.map((domain) => (
                  <SiteDomainItem
                    key={domain.id}
                    domain={domain}
                    closing={closing}
                    edgeMainlandEnabled={edgeMainlandEnabled}
                    acmeSuffix={acmeSuffix}
                    mainlandTarget={mainlandTarget}
                    edgeExpanded={Boolean(expandedEdgeIds[domain.id])}
                    isChecking={checkNow.isPending}
                    checkingTarget={checkingTarget}
                    removePending={remove.isPending}
                    onCheck={(mode) => checkNow.mutate({ id: domain.id, mode })}
                    onDelete={() => setDeletingId(domain.id)}
                    onToggleEdge={() => toggleEdgePanel(domain.id)}
                  />
                ))}
              </div>
            )}

            {canBind && bothEmpty && (
              <div className='border-border space-y-3 border-t pt-4'>
                <div className='space-y-0.5'>
                  <p className='text-sm font-semibold'>
                    {t('Bind custom domains')}
                  </p>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Bind both a site domain and an API domain together. After submitting, add the 2 default-line CNAME records shown below to issue HTTPS certificates automatically.'
                    )}
                  </p>
                </div>
                <div className='grid gap-3 sm:grid-cols-2'>
                  <div className='space-y-1.5'>
                    <Label htmlFor='new-site-domain'>{t('Site domain')}</Label>
                    <Input
                      id='new-site-domain'
                      placeholder='www.example.com'
                      disabled={closing || addPair.isPending}
                      value={siteHostname}
                      onChange={(event) => setSiteHostname(event.target.value)}
                    />
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'A site domain serves web pages, sign-in and console, and rejects model API calls.'
                      )}
                    </p>
                  </div>
                  <div className='space-y-1.5'>
                    <Label htmlFor='new-api-domain'>{t('API domain')}</Label>
                    <Input
                      id='new-api-domain'
                      placeholder='api.example.com'
                      disabled={closing || addPair.isPending}
                      value={apiHostname}
                      onChange={(event) => setApiHostname(event.target.value)}
                    />
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'An API address answers model API calls and also opens your site homepage and console. Search engines do not index it.'
                      )}
                    </p>
                  </div>
                </div>
                {pairDuplicate && (
                  <p role='alert' className='text-destructive text-xs'>
                    {t('Site domain and API domain must be different')}
                  </p>
                )}
                <div>
                  <Button
                    type='button'
                    variant='brand'
                    disabled={
                      closing ||
                      !normalizedSite ||
                      !normalizedApi ||
                      pairDuplicate ||
                      addPair.isPending
                    }
                    onClick={() => addPair.mutate()}
                  >
                    {t('Submit custom domains')}
                  </Button>
                </div>
              </div>
            )}

            {canBind && missingRole && (
              <div className='border-border space-y-3 border-t pt-4'>
                <p className='text-muted-foreground text-xs'>
                  {missingRole === 'base_url'
                    ? t(
                        'Your site domain is configured. Add the matching API domain below, or delete the existing domain to reconfigure both together.'
                      )
                    : t(
                        'Your API domain is configured. Add the matching site domain below, or delete the existing domain to reconfigure both together.'
                      )}
                </p>
                <div className='flex flex-wrap items-end gap-2'>
                  <div className='space-y-1.5'>
                    <Label htmlFor='missing-domain'>
                      {missingRole === 'base_url'
                        ? t('API domain')
                        : t('Site domain')}
                    </Label>
                    <Input
                      id='missing-domain'
                      className='w-64'
                      disabled={closing || addSingleMissing.isPending}
                      placeholder={
                        missingRole === 'base_url'
                          ? 'api.example.com'
                          : 'www.example.com'
                      }
                      value={
                        missingRole === 'base_url' ? apiHostname : siteHostname
                      }
                      onChange={(event) => {
                        if (missingRole === 'base_url') {
                          setApiHostname(event.target.value)
                        } else {
                          setSiteHostname(event.target.value)
                        }
                      }}
                    />
                  </div>
                  <Button
                    type='button'
                    disabled={
                      closing ||
                      addSingleMissing.isPending ||
                      !(missingRole === 'base_url'
                        ? apiHostname.trim()
                        : siteHostname.trim())
                    }
                    onClick={() =>
                      addSingleMissing.mutate({
                        hostname: (missingRole === 'base_url'
                          ? apiHostname
                          : siteHostname
                        ).trim(),
                        role: missingRole,
                      })
                    }
                  >
                    {t('Add')}
                  </Button>
                </div>
              </div>
            )}

            {canBind && bothConfigured && (
              <p className='text-muted-foreground text-xs'>
                {t('To replace a domain, delete it above and bind a new one.')}
              </p>
            )}
          </>
        )}
        <ConfirmDialog
          open={!!deleting && !ownerVerification.verifying}
          onOpenChange={(open) => {
            if (!open && !remove.isPending && !ownerVerification.verifying) {
              setDeletingId(null)
            }
          }}
          title={t('Delete domain')}
          desc={t('Customers can no longer reach your site on {{host}}.', {
            host: deleting?.hostname ?? '',
          })}
          destructive
          isLoading={remove.isPending}
          handleConfirm={() => {
            if (deleting) remove.mutate(deleting.id)
          }}
        />
      </CardContent>
    </Card>
  )
}
