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
import type { TFunction } from 'i18next'

import type { StatusVariant } from '@/components/status-badge'

import type { SiteBrand, SiteDomain } from '../types'

export const BRAND_LIMITS: Record<
  Exclude<keyof SiteBrand, 'logo_url' | 'favicon_url'>,
  number
> = {
  name: 40,
  notice: 500,
  support_contact: 200,
  title: 80,
  tawk_property_id: 64,
  tawk_widget_id: 64,
  wallet_notice: 2000,
  voucher_purchase_url: 500,
  docs_url: 500,
}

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

export function domainVariant(status: SiteDomain['status']): StatusVariant {
  if (status === 'active') return 'success'
  if (status === 'failed') return 'danger'
  return 'warning'
}

export function domainLabel(
  t: TFunction,
  status: SiteDomain['status']
): string {
  if (status === 'active') return t('Active')
  if (status === 'failed') return t('Failed')
  if (status === 'removed') return t('Removed')
  return t('Waiting for DNS')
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

export function edgeCertLabel(
  t: TFunction,
  status: string | undefined
): string {
  switch (status) {
    case 'ready':
      return t('Certificate ready')
    case 'issuing':
      return t('Issuing certificate')
    case 'failed':
      return t('Issuance failed')
    default:
      return t('Waiting for DNS')
  }
}
