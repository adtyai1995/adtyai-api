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

import type { SiteWallet } from '@/features/adty-ledger/site-wallet-labels'
import {
  formatUsdUnits,
  isNegativeAmount,
  parseUsdUnitsOrZero,
} from '@/features/adty-site-shared/money-bigint'
import {
  canonicalReferralAssetUrl,
  isValidOptionalHttpUrl,
} from '@/features/adty-site-shared/url-validation'
import { createIdempotencyKey } from '@/lib/idempotency'

import type { EarningKind, SitePrice } from '../types'

export { canonicalReferralAssetUrl, isNegativeAmount, isValidOptionalHttpUrl }

export const MIN_RETAIL_MULTIPLIER = 1
export const MAX_RETAIL_MULTIPLIER = 10
export const MAX_SITE_REFERRAL_RATE = 0.3
export const MAX_SITE_REFERRAL_RATE_PERCENT = 30

/** Literal t() calls so the key scanner sees every label. */
export function earningKindLabel(t: TFunction, kind: EarningKind): string {
  switch (kind) {
    case 'usage':
      return t('Usage')
    case 'refund':
      return t('Refund')
    case 'bonus':
      return t('Bonus you paid')
    case 'bonus_reversal':
      return t('Bonus returned')
    case 'trial':
      return t('Trial credit')
    case 'skipped':
      return t('Not counted')
  }
}

export type MarginCycleSummary = {
  tierUsd: string
  usedUsd: string
  limit90Usd: string
  availableUsd: string
}

/**
 * Computes the margin cycle summary (tier, used, 90% limit, and currently
 * available draw) using scaled BigInt arithmetic.
 */
export function marginCycleSummary(
  wallet: Pick<
    SiteWallet,
    | 'balance'
    | 'frozen_usd'
    | 'excess_frozen_usd'
    | 'cycle_tier_usd'
    | 'cycle_used_usd'
  >
): MarginCycleSummary {
  const tier = parseUsdUnitsOrZero(wallet.cycle_tier_usd)
  const used = parseUsdUnitsOrZero(wallet.cycle_used_usd)
  const frozen = parseUsdUnitsOrZero(wallet.frozen_usd)
  const excessFrozen = parseUsdUnitsOrZero(wallet.excess_frozen_usd)
  const balance = parseUsdUnitsOrZero(wallet.balance)

  if (tier <= 0n) {
    return {
      tierUsd: formatUsdUnits(tier > 0n ? tier : 0n),
      usedUsd: formatUsdUnits(used > 0n ? used : 0n),
      limit90Usd: '0',
      availableUsd: '0',
    }
  }

  const limit90 = (tier * 9n) / 10n
  const floor10 = tier - limit90
  const capRoom = limit90 - used - frozen
  const cashRoom = balance - frozen - excessFrozen - floor10
  const minRoom = capRoom < cashRoom ? capRoom : cashRoom
  const available = minRoom > 0n ? minRoom : 0n

  return {
    tierUsd: formatUsdUnits(tier),
    usedUsd: formatUsdUnits(used),
    limit90Usd: formatUsdUnits(limit90),
    availableUsd: formatUsdUnits(available),
  }
}

/** A raise that is saved but not in effect yet. */
export type PendingIncrease = {
  group: string
  model?: string
  current: string
  next: string
  at: number
}

/** Pending increases among the site-wide prices, default first then by group. */
export function pendingIncreases(
  prices: SitePrice[] | null | undefined
): PendingIncrease[] {
  return (prices ?? [])
    .filter((price) => price.user_id === 0 && price.pending_at > 0)
    .map((price) => ({
      group: price.group,
      model: price.model || undefined,
      current: price.markup,
      next: price.pending_markup,
      at: price.pending_at,
    }))
    .sort((a, b) => {
      const modelA = a.model ?? ''
      const modelB = b.model ?? ''
      if (modelA !== modelB) {
        if (modelA === '') return -1
        if (modelB === '') return 1
        return modelA.localeCompare(modelB)
      }
      if (a.group === b.group) return 0
      if (a.group === '') return -1
      if (b.group === '') return 1
      return a.group.localeCompare(b.group)
    })
}

/** The site-wide default markup and legacy overrides as editable strings. */
export function siteMarkups(prices: SitePrice[] | null | undefined): {
  defaultMarkup: string
  groups: Record<string, string>
  models: Record<string, string>
} {
  let defaultMarkup = ''
  const groups: Record<string, string> = Object.create(null)
  const models: Record<string, string> = Object.create(null)
  for (const price of prices ?? []) {
    if (price.user_id !== 0) continue
    const model = (price.model ?? '').trim()
    if (model) {
      if (price.group === '') models[model] = price.markup
      continue
    }
    if (price.group === '') defaultMarkup = price.markup
    else groups[price.group] = price.markup
  }
  return { defaultMarkup, groups, models }
}

/** Validates the single site-wide retail multiplier: [1, 10] with up to 4 decimal places. */
export function validRetailMarkup(value: string): boolean {
  const trimmed = value.trim()
  if (!/^(?:\d{1,2}(?:\.\d{0,4})?)$/.test(trimmed)) return false
  const parsed = Number(trimmed)
  return (
    Number.isFinite(parsed) &&
    parsed >= MIN_RETAIL_MULTIPLIER &&
    parsed <= MAX_RETAIL_MULTIPLIER
  )
}

/** Validates subsite invite commission rate: [0, 0.30] (0% to 30%), up to 6 decimal places. */
export function validSiteReferralRate(raw: string): boolean {
  const trimmed = raw.trim()
  if (!/^(?:\d{1,2}(?:\.\d{0,6})?|\.\d{1,6})$/.test(trimmed)) return false
  const parsed = Number(trimmed)
  return (
    Number.isFinite(parsed) && parsed >= 0 && parsed <= MAX_SITE_REFERRAL_RATE
  )
}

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

/** A fresh idempotency key for one mutation. */
export function newIdempotencyKey(): string {
  return createIdempotencyKey()
}
