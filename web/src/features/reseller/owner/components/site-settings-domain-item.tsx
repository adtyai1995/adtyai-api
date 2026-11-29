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
import { AlertCircle, CheckCircle2, Clock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { StatusBadge } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  domainLabel,
  domainVariant,
  edgeCertLabel,
  edgeCertVariant,
  parseVerifyRecords,
} from '@/features/reseller/shared/domain-helpers'
import { formatDomainLastError } from '@/lib/domain-error'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { SiteDomain } from '../types'

function domainStatusIcon(status: string | undefined) {
  if (status === 'active' || status === 'ready') return CheckCircle2
  if (status === 'failed') return AlertCircle
  return Clock
}

function DomainEdgeAccelerationPanel(props: {
  domain: SiteDomain
  acmeSuffix: string
  mainlandTarget: string
  expanded: boolean
  closing: boolean
  isChecking: boolean
  isCheckingEdgeCert: boolean
  onToggle: () => void
  onCheckCert: () => void
}) {
  const { t } = useTranslation()
  const domain = props.domain
  const edgeReady = domain.edge_cert_status === 'ready'
  const edgeFailed = domain.edge_cert_status === 'failed'
  const edgeIssuing = domain.edge_cert_status === 'issuing'
  const edgeMismatch = Boolean(
    domain.edge_cert_error &&
    domain.edge_cert_error.includes('currently points to')
  )
  const canShowStep2 =
    domain.status === 'active' && edgeReady && Boolean(props.mainlandTarget)
  let edgeToggleLabel = t('Configure')
  if (props.expanded) {
    edgeToggleLabel = t('Hide')
  } else if (edgeReady) {
    edgeToggleLabel = t('View')
  }
  const showEdgeError =
    (edgeFailed || edgeMismatch) && Boolean(domain.edge_cert_error)

  return (
    <div className='bg-muted/30 space-y-2.5 rounded-md border px-3 py-2.5'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <span className='text-xs font-medium'>
            {t('Mainland China acceleration (optional)')}
          </span>
          {edgeReady || edgeIssuing || edgeFailed ? (
            <StatusBadge
              variant={edgeCertVariant(domain.edge_cert_status)}
              icon={domainStatusIcon(domain.edge_cert_status)}
              label={edgeCertLabel(t, domain.edge_cert_status)}
              copyable={false}
              className={cn(
                'rounded-full border px-2 text-xs',
                edgeReady && 'border-success/30 bg-success/10',
                edgeFailed && 'border-destructive/30 bg-destructive/10',
                edgeIssuing && 'border-info/30 bg-info/10'
              )}
            />
          ) : (
            <span className='text-muted-foreground text-xs'>
              {t('Not configured')}
            </span>
          )}
          {edgeReady && (domain.edge_cert_not_after ?? 0) > 0 && (
            <span className='text-muted-foreground text-[11px]'>
              {t('Expires {{date}}', {
                date: formatTimestampToDate(domain.edge_cert_not_after),
              })}
            </span>
          )}
        </div>
        <Button
          type='button'
          size='sm'
          variant='ghost'
          className='h-7 px-2 text-xs'
          onClick={props.onToggle}
        >
          {edgeToggleLabel}
        </Button>
      </div>
      {props.expanded && (
        <div className='space-y-2.5 border-t pt-2.5'>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Optional: speed up mainland China homepage visits through the platform edge node. Your API domain stays on Cloudflare.'
            )}
          </p>
          <div className='space-y-1.5'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <p className='text-xs font-medium'>
                {t(
                  'Step 1: Add the ACME certificate verification CNAME (default line)'
                )}
              </p>
              {!edgeReady && (
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  className='h-7 text-xs'
                  disabled={props.closing || props.isChecking}
                  onClick={props.onCheckCert}
                >
                  {props.isCheckingEdgeCert
                    ? t('Checking certificate...')
                    : t('Check certificate')}
                </Button>
              )}
            </div>
            <div className='bg-background grid gap-2 rounded-md border p-2.5 text-xs sm:grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)] sm:items-center'>
              <Badge variant='outline' className='w-fit font-mono'>
                CNAME
              </Badge>
              <div className='flex min-w-0 items-center justify-between gap-1.5'>
                <div className='min-w-0'>
                  <span className='text-muted-foreground block text-[11px]'>
                    {t('Host record')}
                  </span>
                  <span className='block truncate font-mono'>
                    {`_acme-challenge.${domain.hostname}`}
                  </span>
                </div>
                <CopyButton value={`_acme-challenge.${domain.hostname}`} />
              </div>
              <div className='flex min-w-0 items-center justify-between gap-1.5'>
                <div className='min-w-0'>
                  <span className='text-muted-foreground block text-[11px]'>
                    {t('Record value')}
                  </span>
                  <span className='block truncate font-mono'>
                    {`${domain.edge_acme_alias}.${props.acmeSuffix}`}
                  </span>
                </div>
                <CopyButton
                  value={`${domain.edge_acme_alias}.${props.acmeSuffix}`}
                />
              </div>
            </div>
          </div>
          {showEdgeError && (
            <p className='text-destructive text-xs'>
              {formatDomainLastError(domain.edge_cert_error, t)}
            </p>
          )}
          {!showEdgeError && !edgeReady && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Add the CNAME record above and click "Check certificate" to issue the edge certificate.'
              )}
            </p>
          )}
          {canShowStep2 ? (
            <div className='space-y-1.5'>
              <p className='text-xs font-medium'>
                {t(
                  'Step 2: Point your mainland China DNS line to the acceleration target'
                )}
              </p>
              <div className='bg-background grid gap-2 rounded-md border p-2.5 text-xs sm:grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)] sm:items-center'>
                <Badge variant='outline' className='w-fit font-mono'>
                  CNAME
                </Badge>
                <div className='flex min-w-0 items-center justify-between gap-1.5'>
                  <div className='min-w-0'>
                    <span className='text-muted-foreground block text-[11px]'>
                      {t('Host record')} · {t('Mainland China line')}
                    </span>
                    <span className='block truncate font-mono'>
                      {domain.hostname}
                    </span>
                  </div>
                  <CopyButton value={domain.hostname} />
                </div>
                <div className='flex min-w-0 items-center justify-between gap-1.5'>
                  <div className='min-w-0'>
                    <span className='text-muted-foreground block text-[11px]'>
                      {t('Record value')}
                    </span>
                    <span className='block truncate font-mono'>
                      {props.mainlandTarget}
                    </span>
                  </div>
                  <CopyButton value={props.mainlandTarget} />
                </div>
              </div>
              <p className='text-muted-foreground text-[11px]'>
                {t(
                  'Keep the default/overseas CNAME pointing to Cloudflare. Requires a DNS provider that supports split-line routing (such as AliDNS or DNSPod).'
                )}
              </p>
            </div>
          ) : (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Step 2 will appear automatically once the domain is active and the edge certificate is ready.'
              )}
            </p>
          )}
        </div>
      )}
    </div>
  )
}

export function SiteDomainItem(props: {
  domain: SiteDomain
  closing: boolean
  edgeMainlandEnabled: boolean
  acmeSuffix: string
  mainlandTarget: string
  edgeExpanded: boolean
  isChecking: boolean
  checkingTarget: { id: number; mode: 'dns' | 'edge_cert' } | null
  removePending: boolean
  onCheck: (mode: 'dns' | 'edge_cert') => void
  onDelete: () => void
  onToggleEdge: () => void
}) {
  const { t } = useTranslation()
  const domain = props.domain
  const verifyRecords = parseVerifyRecords(domain.verify_records)
  const showEdgePanel =
    props.edgeMainlandEnabled &&
    domain.role === 'site' &&
    Boolean(domain.edge_acme_alias && props.acmeSuffix) &&
    (domain.status === 'active' || domain.status === 'pending')
  const isCheckingDns =
    props.checkingTarget?.id === domain.id &&
    props.checkingTarget.mode === 'dns' &&
    props.isChecking
  const isCheckingEdgeCert =
    props.checkingTarget?.id === domain.id &&
    props.checkingTarget.mode === 'edge_cert' &&
    props.isChecking

  return (
    <div className='space-y-2.5 rounded-lg border p-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <span className='font-mono text-sm font-medium'>
            {domain.hostname}
          </span>
          <Badge variant='secondary'>
            {domain.role === 'base_url' ? t('API domain') : t('Site domain')}
          </Badge>
        </div>
        <div className='flex items-center gap-2'>
          <StatusBadge
            variant={domainVariant(domain.status)}
            icon={domainStatusIcon(domain.status)}
            label={domainLabel(t, domain.status)}
            copyable={false}
            className={cn(
              'rounded-full border px-2 text-xs',
              domain.status === 'active' && 'border-success/30 bg-success/10',
              domain.status === 'failed' &&
                'border-destructive/30 bg-destructive/10',
              domain.status === 'pending' && 'border-warning/30 bg-warning/10'
            )}
          />
          {domain.status === 'pending' && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.closing || props.isChecking}
              onClick={() => props.onCheck('dns')}
            >
              {isCheckingDns ? t('Checking DNS...') : t('Check DNS now')}
            </Button>
          )}
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={props.onDelete}
            disabled={props.removePending}
          >
            {t('Delete')}
          </Button>
        </div>
      </div>
      {domain.status !== 'active' &&
        domain.verify_records &&
        (verifyRecords.length > 0 ? (
          <div className='space-y-2 pt-0.5'>
            <p className='text-muted-foreground text-xs font-medium'>
              {t('DNS records to add')}
            </p>
            <div className='grid gap-2'>
              {verifyRecords.map((rec) => (
                <div
                  key={`${rec.type}-${rec.name}-${rec.value}`}
                  className='bg-muted/40 grid gap-2 rounded-md border p-2.5 text-xs sm:grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)] sm:items-center'
                >
                  <Badge variant='outline' className='w-fit font-mono'>
                    {rec.type}
                  </Badge>
                  <div className='flex min-w-0 items-center justify-between gap-1.5'>
                    <div className='min-w-0'>
                      <span className='text-muted-foreground block text-[11px]'>
                        {t('Host record')}
                      </span>
                      <span className='block truncate font-mono'>
                        {rec.name}
                      </span>
                    </div>
                    <CopyButton value={rec.name} />
                  </div>
                  <div className='flex min-w-0 items-center justify-between gap-1.5'>
                    <div className='min-w-0'>
                      <span className='text-muted-foreground block text-[11px]'>
                        {t('Record value')}
                      </span>
                      <span className='block truncate font-mono'>
                        {rec.value}
                      </span>
                    </div>
                    <CopyButton value={rec.value} />
                  </div>
                </div>
              ))}
            </div>
          </div>
        ) : (
          <pre className='bg-muted overflow-x-auto rounded p-2 text-xs'>
            {domain.verify_records}
          </pre>
        ))}
      {domain.last_error && (
        <p className='text-destructive text-xs'>
          {formatDomainLastError(domain.last_error, t)}
        </p>
      )}
      {showEdgePanel && (
        <DomainEdgeAccelerationPanel
          domain={domain}
          acmeSuffix={props.acmeSuffix}
          mainlandTarget={props.mainlandTarget}
          expanded={props.edgeExpanded}
          closing={props.closing}
          isChecking={props.isChecking}
          isCheckingEdgeCert={isCheckingEdgeCert}
          onToggle={props.onToggleEdge}
          onCheckCert={() => props.onCheck('edge_cert')}
        />
      )}
    </div>
  )
}
