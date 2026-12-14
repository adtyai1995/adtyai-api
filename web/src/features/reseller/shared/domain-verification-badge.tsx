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

import type { StatusVariant } from '@/components/status-badge'
import { cn } from '@/lib/utils'

import { domainCleanupLabel, type DomainState } from './domain-helpers'

type VerificationBadgeTone =
  | 'success'
  | 'warning'
  | 'info'
  | 'danger'
  | 'neutral'

function verificationToneFromVariant(
  variant: StatusVariant | null | undefined
): VerificationBadgeTone {
  if (
    variant === 'success' ||
    variant === 'green' ||
    variant === 'light-green'
  ) {
    return 'success'
  }
  if (variant === 'danger' || variant === 'red') {
    return 'danger'
  }
  if (
    variant === 'info' ||
    variant === 'blue' ||
    variant === 'light-blue' ||
    variant === 'cyan' ||
    variant === 'teal'
  ) {
    return 'info'
  }
  if (
    variant === 'warning' ||
    variant === 'amber' ||
    variant === 'orange' ||
    variant === 'yellow'
  ) {
    return 'warning'
  }
  return 'neutral'
}

function verificationToneFromStatus(
  status: string | undefined
): VerificationBadgeTone {
  switch ((status ?? '').trim().toLowerCase()) {
    case 'active':
    case 'ready':
    case 'verified':
    case 'healthy':
    case 'configured':
      return 'success'
    case 'failed':
    case 'unhealthy':
    case 'error':
      return 'danger'
    case 'issuing':
      return 'info'
    case 'pending':
    case 'waiting_dns':
    case 'validating':
    case 'queued':
    case 'retry':
      return 'warning'
    default:
      return 'neutral'
  }
}

export function DomainVerificationBadge(props: {
  label: string
  status?: string
  variant?: StatusVariant | null
  className?: string
}) {
  const tone =
    props.variant !== undefined
      ? verificationToneFromVariant(props.variant)
      : verificationToneFromStatus(props.status)

  return (
    <span
      data-slot='domain-verification-badge'
      data-tone={tone}
      className={cn(
        'inline-flex w-fit shrink-0 items-center gap-1 rounded-full border px-2.5 py-0.5 text-xs leading-none font-medium whitespace-nowrap',
        tone === 'success' && 'border-success/40 bg-success/12 text-success',
        tone === 'danger' &&
          'border-destructive/35 bg-destructive/10 text-destructive',
        tone === 'info' && 'border-info/35 bg-info/10 text-info',
        tone === 'warning' && 'border-warning/35 bg-warning/10 text-warning',
        tone === 'neutral' && 'border-border bg-muted text-muted-foreground',
        props.className
      )}
    >
      {tone === 'success' && (
        <CheckCircle2 className='size-3.5 shrink-0' aria-hidden='true' />
      )}
      {tone === 'danger' && (
        <AlertCircle className='size-3.5 shrink-0' aria-hidden='true' />
      )}
      {(tone === 'warning' || tone === 'info') && (
        <Clock className='size-3.5 shrink-0' aria-hidden='true' />
      )}
      <span>{props.label}</span>
    </span>
  )
}

export function DomainCleanupRow(props: { domain: DomainState }) {
  const { t } = useTranslation()
  const domain = props.domain
  return (
    <div className='flex flex-wrap items-center justify-between gap-2 p-3 text-sm'>
      <div className='flex min-w-0 flex-wrap items-center gap-2'>
        <span className='font-mono font-medium break-all'>
          {domain.hostname}
        </span>
        <span className='text-muted-foreground text-xs'>
          {domain.role === 'base_url' ? t('API domain') : t('Site domain')}
        </span>
      </div>
      <DomainVerificationBadge
        variant='warning'
        label={domainCleanupLabel(t, domain)}
      />
    </div>
  )
}
