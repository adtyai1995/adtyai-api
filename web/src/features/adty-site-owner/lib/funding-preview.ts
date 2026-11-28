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
import type { SiteWallet } from '@/features/adty-ledger/site-wallet-labels'
import {
  maxBigInt,
  minBigInt,
  parseUsdUnits,
  parseUsdUnitsOrZero,
  USD_SCALE,
  USD_SCALE_FACTOR,
} from '@/features/adty-site-shared/money-bigint'

const TWO_DECIMAL_PATTERN = /^\d+(?:\.\d{1,2})?$/
export const DEFAULT_MAX_SINGLE_WALLET_USD = 100_000
const MAX_SINGLE_WALLET_USD_UNITS =
  BigInt(DEFAULT_MAX_SINGLE_WALLET_USD) * USD_SCALE_FACTOR

export type OwnerFundingPreview = {
  valid: boolean
  exceedsMax: boolean
  amount: bigint
  earningsAvailable: bigint
  marginFloor: bigint
  marginExcessAvailable: bigint
  fromEarnings: bigint
  fromMargin: bigint
  shortfall: bigint
  sufficient: boolean
}

function toUnits(raw: string | undefined): bigint {
  return parseUsdUnitsOrZero(raw)
}

function totalFrozenUnits(wallet: SiteWallet | undefined): bigint {
  if (!wallet) return 0n
  if (wallet.frozen_balance !== undefined && wallet.frozen_balance !== '') {
    return maxBigInt(0n, toUnits(wallet.frozen_balance))
  }
  return (
    maxBigInt(0n, toUnits(wallet.frozen_usd)) +
    maxBigInt(0n, toUnits(wallet.excess_frozen_usd))
  )
}

export function formatFundingUsd(value: bigint | number | string): string {
  let units: bigint
  if (typeof value === 'bigint') {
    units = value
  } else if (typeof value === 'number') {
    if (!Number.isFinite(value) || value <= 0) return '0.00'
    units = toUnits(value.toFixed(USD_SCALE))
  } else {
    units = toUnits(value)
  }
  if (units <= 0n) return '0.00'
  const whole = units / USD_SCALE_FACTOR
  const frac = (units % USD_SCALE_FACTOR).toString().padStart(USD_SCALE, '0')
  const trimmedFrac = frac.replace(/0+$/, '')
  const displayFrac = trimmedFrac.length < 2 ? frac.slice(0, 2) : trimmedFrac
  return `${whole.toString()}.${displayFrac}`
}

/**
 * Computes the automatic owner funding split for manual customer/team balance
 * credits and site vouchers: available earnings first, then margin strictly
 * above the site level's required deposit floor.
 */
export function computeOwnerFundingPreview(
  wallets: SiteWallet[],
  amountRaw: string,
  maxAmount: number = DEFAULT_MAX_SINGLE_WALLET_USD
): OwnerFundingPreview {
  const earnings = wallets.find((item) => item.kind === 'earnings')
  const margin = wallets.find((item) => item.kind === 'margin')

  const earningsAvailUnits = maxBigInt(
    0n,
    toUnits(earnings?.balance) - totalFrozenUnits(earnings)
  )
  const marginFloorUnits = maxBigInt(0n, toUnits(margin?.required_balance))
  const marginExcessUnits = maxBigInt(
    0n,
    toUnits(margin?.balance) - totalFrozenUnits(margin) - marginFloorUnits
  )

  const maxUnits =
    Number.isFinite(maxAmount) && maxAmount > 0
      ? toUnits(maxAmount.toFixed(USD_SCALE))
      : MAX_SINGLE_WALLET_USD_UNITS

  const trimmed = amountRaw.trim()
  if (!TWO_DECIMAL_PATTERN.test(trimmed)) {
    return {
      valid: false,
      exceedsMax: false,
      amount: 0n,
      earningsAvailable: earningsAvailUnits,
      marginFloor: marginFloorUnits,
      marginExcessAvailable: marginExcessUnits,
      fromEarnings: 0n,
      fromMargin: 0n,
      shortfall: 0n,
      sufficient: false,
    }
  }
  const amountUnits = parseUsdUnits(trimmed)
  if (amountUnits === null || amountUnits <= 0n) {
    return {
      valid: false,
      exceedsMax: false,
      amount: 0n,
      earningsAvailable: earningsAvailUnits,
      marginFloor: marginFloorUnits,
      marginExcessAvailable: marginExcessUnits,
      fromEarnings: 0n,
      fromMargin: 0n,
      shortfall: 0n,
      sufficient: false,
    }
  }
  if (amountUnits > maxUnits) {
    return {
      valid: false,
      exceedsMax: true,
      amount: amountUnits,
      earningsAvailable: earningsAvailUnits,
      marginFloor: marginFloorUnits,
      marginExcessAvailable: marginExcessUnits,
      fromEarnings: 0n,
      fromMargin: 0n,
      shortfall: 0n,
      sufficient: false,
    }
  }

  const fromEarningsUnits = minBigInt(earningsAvailUnits, amountUnits)
  const neededMarginUnits = amountUnits - fromEarningsUnits
  const fromMarginUnits = minBigInt(marginExcessUnits, neededMarginUnits)
  const shortfallUnits = maxBigInt(0n, neededMarginUnits - marginExcessUnits)

  return {
    valid: true,
    exceedsMax: false,
    amount: amountUnits,
    earningsAvailable: earningsAvailUnits,
    marginFloor: marginFloorUnits,
    marginExcessAvailable: marginExcessUnits,
    fromEarnings: fromEarningsUnits,
    fromMargin: fromMarginUnits,
    shortfall: shortfallUnits,
    sufficient: shortfallUnits === 0n,
  }
}
