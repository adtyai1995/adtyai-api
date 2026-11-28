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
import {
  auditSnippet,
  referralAuditActionLabel,
} from '@/lib/audit-labels'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export { auditSnippet }

export const MAX_SITE_REFERRAL_RATE_PERCENT = 30

/** Validates subsite invite commission rate in percent: [0, 30], up to 4 decimal places. */
export function validSiteReferralRatePercent(raw: string): boolean {
  const trimmed = raw.trim()
  if (!/^(?:\d{1,2}(?:\.\d{0,4})?|\.\d{1,4})$/.test(trimmed)) return false
  const parsed = Number(trimmed)
  return (
    Number.isFinite(parsed) &&
    parsed >= 0 &&
    parsed <= MAX_SITE_REFERRAL_RATE_PERCENT
  )
}

/** Converts a stored decimal fraction string (e.g. "0.15") to percentage string ("15"). */
export function decimalRateToPercentString(raw: string | undefined): string {
  const trimmed = (raw ?? '').trim()
  if (trimmed === '') return ''
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed)) return ''
  return String(Number((parsed * 100).toFixed(4)))
}

/** Converts a percentage string (e.g. "15") to decimal fraction string ("0.15") for API storage. */
export function percentStringToDecimalRate(raw: string): string {
  const trimmed = raw.trim()
  if (trimmed === '') return ''
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed)) return ''
  return String(Number((parsed / 100).toFixed(6)))
}

export type SubsiteAffiliateFilter = {
  userId: number
  username?: string
}

export const COMMISSION_STATUS_OPTIONS = [
  'pending_coverage',
  'risk_held',
  'covered',
  'available',
  'clawed_back',
] as const

export type SiteRiskCommissionAction = 'release' | 'void'

export async function postOwnerSiteCommissionRiskAction(
  id: number,
  action: SiteRiskCommissionAction,
  reason?: string
): Promise<void> {
  const res = await api.post<{ success: boolean; message?: string }>(
    `/api/adty/site/referral/commissions/${id}/${action}`,
    { reason: reason?.trim() || '' }
  )
  requireServerSuccess(res.data)
}

export function formatSiteRate(raw: string | undefined): string {
  const trimmed = (raw ?? '').trim()
  if (trimmed === '') return '-'
  const value = Number(trimmed)
  if (!Number.isFinite(value)) return trimmed
  const pct = value <= 1 ? value * 100 : value
  return `${Number(pct.toFixed(4))}%`
}

/** Literal t() calls so the i18n key scanner sees every status label. */
export function siteCommissionStatusLabel(
  t: TFunction,
  status: string
): string {
  switch (status) {
    case 'pending_coverage':
      return t('Pending coverage')
    case 'risk_held':
      return t('Risk held')
    case 'covered':
    case 'pending':
      return t('Settling')
    case 'available':
      return t('Withdrawable')
    case 'frozen':
      return t('Withdrawing')
    case 'paid':
      return t('Withdrawn')
    case 'void':
      return t('Voided')
    case 'clawed_back':
      return t('Clawed back')
    default:
      return status || '-'
  }
}

export function siteCommissionStatusVariant(status: string): StatusVariant {
  if (status === 'available') return 'success'
  if (
    status === 'pending_coverage' ||
    status === 'covered' ||
    status === 'pending'
  ) {
    return 'warning'
  }
  if (status === 'frozen') return 'info'
  if (status === 'clawed_back' || status === 'risk_held') return 'danger'
  return 'neutral'
}

export function coverageStatusLabel(t: TFunction, status: string): string {
  switch (status) {
    case 'covered':
    case 'full':
      return t('Fully covered')
    case 'partial':
      return t('Partially covered')
    case 'risk_held':
      return t('Risk held')
    case 'pending':
    case 'pending_coverage':
    case 'uncovered':
      return t('Uncovered')
    default:
      return status
  }
}

export function siteAuditActionLabel(t: TFunction, action: string): string {
  switch (action) {
    case 'coverage_resume':
      return t('Resumed pending commission coverage')
    case 'commission_risk_release':
      return t('Released risk-held commission')
    case 'commission_risk_void':
      return t('Voided risk-held commission')
    case 'invite_bind':
      return t('Bound invite manually')
    case 'withdrawal_fail':
      return t('Recorded failed withdrawal')
    default:
      return referralAuditActionLabel(t, action)
  }
}
