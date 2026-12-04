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
import { USDT_NETWORKS } from '@/lib/withdrawal-shared'

import type { ReferralSettings } from '../api'

export {
  canonicalWithdrawMethods,
  canonicalWithdrawNetworks,
  type CashWithdrawMethod,
} from '@/lib/withdrawal-shared'

export type MoneyKey = 'default_rate' | 'min_withdraw_usd'
export type RuleKey =
  | 'cookie_ttl_days'
  | 'freeze_days'
  | 'cancel_window_minutes'
  | 'self_invite_window_days'
  | 'batch_register_threshold'
  | 'batch_register_window_hours'

export const DEFAULT_FREEZE_DAYS = 7

export const MONEY_KEYS: MoneyKey[] = ['default_rate', 'min_withdraw_usd']
export const RULE_KEYS: RuleKey[] = [
  'cookie_ttl_days',
  'freeze_days',
  'cancel_window_minutes',
  'self_invite_window_days',
  'batch_register_threshold',
  'batch_register_window_hours',
]

export const RULE_MIN: Record<RuleKey, number> = {
  cookie_ttl_days: 1,
  freeze_days: 0,
  cancel_window_minutes: 0,
  self_invite_window_days: 1,
  batch_register_threshold: 0,
  batch_register_window_hours: 1,
}

export const RULE_MAX: Partial<Record<RuleKey, number>> = {
  freeze_days: 90,
}

export function isValidRuleDraft(key: RuleKey, raw: string): boolean {
  const trimmed = raw.trim()
  if (trimmed === '') return false
  const value = Number(trimmed)
  if (!Number.isInteger(value) || value < RULE_MIN[key]) return false
  const max = RULE_MAX[key]
  if (max !== undefined && value > max) return false
  return true
}

export type Drafts = Record<MoneyKey | RuleKey, string> & { cny_rate: string }

export function toDrafts(settings: ReferralSettings): Drafts {
  const drafts = { cny_rate: settings.withdraw_cny_rate } as Drafts
  for (const key of MONEY_KEYS) {
    const value = settings[key]
    drafts[key] = value === null || value === undefined ? '' : String(value)
  }
  for (const key of RULE_KEYS) {
    if (key === 'freeze_days') {
      const rawFreeze = settings.freeze_days
      const normalized =
        rawFreeze === null || rawFreeze === undefined
          ? DEFAULT_FREEZE_DAYS
          : Math.max(rawFreeze, 0)
      drafts[key] = String(normalized)
    } else {
      drafts[key] = String(settings[key])
    }
  }
  return drafts
}

export function changedNetworkFees(
  current: Record<string, string>,
  baseline?: Record<string, string>
): Record<string, string> {
  return Object.fromEntries(
    USDT_NETWORKS.filter(
      (network) => (current[network] ?? '') !== (baseline?.[network] ?? '')
    ).map((network) => [network, current[network] ?? ''])
  )
}
