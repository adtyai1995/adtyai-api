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
  availableUsdtNetworks,
  WITHDRAWAL_STATUS_LABELS,
  WITHDRAWAL_STATUS_VARIANTS,
  WITHDRAWAL_TARGET_LABELS,
} from '@/lib/withdrawal-shared'

import type {
  ActiveWithdrawalAccountType,
  ReferralCommissionStatus,
  ReferralProfile,
  WithdrawalAccountType,
} from '../types'

export {
  availableUsdtNetworks,
  WITHDRAWAL_STATUS_LABELS,
  WITHDRAWAL_STATUS_VARIANTS,
  WITHDRAWAL_TARGET_LABELS,
}

// Values are i18n keys; render them with t().

export const COMMISSION_STATUS_VARIANTS: Record<
  ReferralCommissionStatus,
  StatusVariant
> = {
  pending: 'warning',
  pending_coverage: 'warning',
  covered: 'warning',
  risk_held: 'danger',
  available: 'success',
  frozen: 'info',
  paid: 'neutral',
  void: 'neutral',
  clawed_back: 'danger',
}

/** Literal t() calls so the i18n scanner sees every commission status label. */
export function commissionStatusLabel(t: TFunction, status: string): string {
  switch (status) {
    case 'pending':
      return t('Settling')
    case 'pending_coverage':
      return t('Pending coverage')
    case 'covered':
      return t('In freeze period')
    case 'risk_held':
      return t('Risk held')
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

/** Literal t() calls for commission source kinds. */
export function commissionSourceLabel(
  t: TFunction,
  sourceType?: string
): string {
  switch (sourceType) {
    case 'consume_hourly':
      return t('Hourly consumption')
    case 'topup':
      return t('Top-up')
    case 'site_invite':
      return t('Site invite')
    default:
      return sourceType || '-'
  }
}

/** Which targets the admin has enabled and configured (adty convention I: no built-in minimum, fee or rate). */
export function withdrawTargetAvailable(
  profile: ReferralProfile,
  target: WithdrawalAccountType
): boolean {
  if (target === 'balance') return true
  if (target === 'wechat') return false
  if (
    Array.isArray(profile.withdraw_methods) &&
    !profile.withdraw_methods.includes(target)
  ) {
    return false
  }
  if (profile.min_withdraw_usd === null) return false
  if (target === 'usdt') {
    if (profile.usdt_withdraw_fee === null) return false
    return availableUsdtNetworks(profile.withdraw_usdt_networks).length > 0
  }
  return profile.cny_rate !== ''
}

/** Active targets shown to the promoter (balance is always first; external methods only if enabled). */
export function availableWithdrawalTargets(
  profile: ReferralProfile
): ActiveWithdrawalAccountType[] {
  const targets: ActiveWithdrawalAccountType[] = ['balance']
  if (withdrawTargetAvailable(profile, 'usdt')) targets.push('usdt')
  if (withdrawTargetAvailable(profile, 'alipay')) targets.push('alipay')
  return targets
}
