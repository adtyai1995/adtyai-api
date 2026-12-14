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
import type { QueryClient, QueryKey } from '@tanstack/react-query'

import type { StatusVariant } from '@/components/status-badge'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import type { SiteDomainStatus } from '@/lib/site-types'

export type DomainVerifyRecord = {
  type: string
  name: string
  value: string
}

export function parseVerifyRecords(
  raw: string | undefined
): DomainVerifyRecord[] {
  if (!raw) return []
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter(
      (item): item is DomainVerifyRecord =>
        typeof item === 'object' &&
        item !== null &&
        typeof (item as DomainVerifyRecord).type === 'string' &&
        typeof (item as DomainVerifyRecord).name === 'string' &&
        typeof (item as DomainVerifyRecord).value === 'string'
    )
  } catch {
    return []
  }
}

export function normalizeDisplayUrl(raw: string | undefined): string {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return ''
  if (/^https?:\/\//i.test(trimmed)) return trimmed
  return `https://${trimmed}`
}

export type DomainState = {
  id: number
  hostname: string
  role?: string
  status: string
  desired_state?: string
  automation_state?: string
}

export function isDomainBound(domain: DomainState): boolean {
  return domain.status !== 'removed' && domain.desired_state !== 'removed'
}

/** Access stops at revocation, before the provider finishes cleanup. */
export function isDomainCleanupPending(domain: DomainState): boolean {
  return domain.desired_state === 'removed' && domain.status !== 'removed'
}

export function domainCleanupLabel(
  t: (key: string) => string,
  domain: DomainState
): string {
  return domain.automation_state === 'retry'
    ? t('Disabled · Retrying cleanup')
    : t('Disabled · Cleanup in progress')
}

export function domainCleanupInterval(
  domains?: DomainState[] | null
): number | false {
  return domains?.some(isDomainCleanupPending) ? 15_000 : false
}

/** DELETE confirms revocation, not completion of provider cleanup. */
export async function confirmDomainRemoval(
  client: QueryClient,
  queryKey: QueryKey,
  id: number
) {
  await client.cancelQueries({ queryKey })
  setAuthQueryData<{ domains: DomainState[] | null }>(
    client,
    queryKey,
    (current) => {
      if (!current?.domains) return undefined
      return {
        ...current,
        domains: current.domains.map((domain) =>
          domain.id === id && isDomainBound(domain)
            ? {
                ...domain,
                desired_state: 'removed',
                automation_state: 'queued',
              }
            : domain
        ),
      }
    }
  )
}

/** A cached default address may still name the domain being unbound. */
export function isDomainAddressRemoved(
  address: string,
  domains: DomainState[]
): boolean {
  const host = address
    .replace(/^https?:\/\//i, '')
    .split(/[/:]/)[0]
    .toLowerCase()
  return domains.some(
    (domain) => domain.hostname.toLowerCase() === host && !isDomainBound(domain)
  )
}

export function domainVariant(status: SiteDomainStatus): StatusVariant {
  if (status === 'active') return 'success'
  if (status === 'failed') return 'danger'
  return 'warning'
}

export function domainLabel(
  t: (key: string) => string,
  status: SiteDomainStatus | string,
  options?: { preserveUnknown?: boolean }
): string {
  switch (status) {
    case 'active':
      return t('Active')
    case 'pending':
      return t('Waiting for DNS')
    case 'failed':
      return t('Failed')
    case 'removed':
      return t('Removed')
    case 'disabled':
      return t('Disabled')
    default:
      if (options?.preserveUnknown && status) return status
      return t('Waiting for DNS')
  }
}

export function edgeCertVariant(status: string | undefined): StatusVariant {
  switch (status) {
    case 'ready':
      return 'success'
    case 'failed':
      return 'danger'
    case 'issuing':
      return 'info'
    default:
      return 'warning'
  }
}

/** Shared edge certificate status label; returns fallback/Waiting for DNS when unknown. */
export function edgeCertLabel(
  t: (key: string) => string,
  status: string | undefined,
  options?: { preserveUnknown?: boolean }
): string {
  switch (status) {
    case 'ready':
      return t('Certificate ready')
    case 'issuing':
      return t('Issuing certificate')
    case 'failed':
      return t('Issuance failed')
    case 'waiting_dns':
      return t('Waiting for DNS')
    default:
      if (options?.preserveUnknown && status) return status
      return t('Waiting for DNS')
  }
}
