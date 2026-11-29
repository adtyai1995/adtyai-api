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
import { getCachedNumberFormat } from '@/lib/format'

export const USD_SCALE = 8
export const USD_SCALE_FACTOR = 100_000_000n

const USD_DECIMAL_RE = /^([+-])?(?:(\d+)(?:\.(\d*))?|\.(\d+))$/

export type ParseUsdUnitsOptions = {
  /** How to handle fractional digits past 8 decimal places. Defaults to 'reject'. */
  overflow?: 'reject' | 'truncate' | 'ceil'
  /** Whether negative numbers are accepted. Defaults to true. */
  allowNegative?: boolean
  /** Optional stricter max decimal places (e.g. 2 for 2-decimal inputs). */
  maxDecimals?: number
}

/** Parses a decimal USD string into fixed-point 1e8 BigInt units (matching decimal(20,8)). */
export function parseUsdUnits(
  raw: string | undefined | null,
  options?: ParseUsdUnitsOptions
): bigint | null {
  if (raw === undefined || raw === null) return null
  const trimmed = raw.trim()
  if (trimmed === '') return null
  const match = USD_DECIMAL_RE.exec(trimmed)
  if (!match) return null
  const isNegative = match[1] === '-'
  if (isNegative && options?.allowNegative === false) return null
  const sign = isNegative ? -1n : 1n
  const intPart = match[2] ?? '0'
  const fracPart = match[3] ?? match[4] ?? ''
  if (
    options?.maxDecimals !== undefined &&
    fracPart.length > options.maxDecimals
  ) {
    return null
  }
  const overflow = options?.overflow ?? 'reject'
  if (fracPart.length > USD_SCALE && overflow === 'reject') {
    return null
  }
  const normalizedFrac = fracPart.slice(0, USD_SCALE).padEnd(USD_SCALE, '0')
  let units =
    sign * (BigInt(intPart) * USD_SCALE_FACTOR + BigInt(normalizedFrac))
  if (
    overflow === 'ceil' &&
    fracPart.length > USD_SCALE &&
    sign > 0n &&
    /[1-9]/.test(fracPart.slice(USD_SCALE))
  ) {
    units += 1n
  }
  return units
}

/** Parses a decimal USD string into 1e8 BigInt units, defaulting invalid/empty inputs to 0n. */
export function parseUsdUnitsOrZero(
  raw: string | undefined | null,
  options?: ParseUsdUnitsOptions
): bigint {
  return parseUsdUnits(raw, { overflow: 'truncate', ...options }) ?? 0n
}

export type FormatUsdUnitsOptions = {
  /** Minimum decimal places to retain (0 strips all trailing zeros; 2 produces e.g. "10.00"). */
  minFractionDigits?: number
}

/** Formats fixed-point 1e8 BigInt units to a plain decimal string without scientific notation. */
export function formatUsdUnits(
  units: bigint,
  options?: FormatUsdUnitsOptions
): string {
  const minFractionDigits = Math.max(
    0,
    Math.min(USD_SCALE, options?.minFractionDigits ?? 0)
  )
  if (units === 0n) {
    return minFractionDigits > 0 ? `0.${'0'.repeat(minFractionDigits)}` : '0'
  }
  const negative = units < 0n
  const abs = negative ? -units : units
  const whole = abs / USD_SCALE_FACTOR
  const fullFrac = (abs % USD_SCALE_FACTOR).toString().padStart(USD_SCALE, '0')
  const trimmedFrac = fullFrac.replace(/0+$/, '')
  const frac =
    trimmedFrac.length < minFractionDigits
      ? fullFrac.slice(0, minFractionDigits)
      : trimmedFrac
  const prefix = negative ? '-' : ''
  return frac === '' ? `${prefix}${whole}` : `${prefix}${whole}.${frac}`
}

export function maxBigInt(a: bigint, b: bigint): bigint {
  return a > b ? a : b
}

export function minBigInt(a: bigint, b: bigint): bigint {
  return a < b ? a : b
}

/** True when a decimal string is strictly positive (> 0) with valid decimal syntax. */
export function isPositiveDecimalUsd(
  raw: string | undefined | null,
  maxDecimals = USD_SCALE
): boolean {
  const units = parseUsdUnits(raw, {
    allowNegative: false,
    maxDecimals,
    overflow: 'reject',
  })
  return units !== null && units > 0n
}

/** True for a decimal string strictly below zero ("-0.00" counts as zero). */
export function isNegativeAmount(value: string | undefined): boolean {
  const units = parseUsdUnits(value, { overflow: 'truncate' })
  if (units !== null) return units < 0n
  return Number(value ?? 0) < 0
}

/** True when a numeric string or number represents zero (including empty / "-0.00"). */
export function isZeroAmount(value: string | number | undefined): boolean {
  if (value == null) return true
  if (typeof value === 'number') {
    return Number.isFinite(value) && value === 0
  }
  const trimmed = value.trim()
  if (trimmed === '') return true
  const units = parseUsdUnits(trimmed, { overflow: 'truncate' })
  if (units !== null) return units === 0n
  const parsed = Number(trimmed)
  return Number.isFinite(parsed) && parsed === 0
}

/** Formats a USD number with at least 2 decimal places using a cached Intl.NumberFormat. */
export function formatUsd(
  value: number,
  locale: string | undefined,
  maximumFractionDigits = 2
): string {
  return `$${getCachedNumberFormat(locale, {
    minimumFractionDigits: 2,
    maximumFractionDigits,
  }).format(value)}`
}

/**
 * Formats a quoted payment amount keeping >= 2 fractional digits while
 * preserving higher-precision upstream quotes (e.g. USDT micro-offsets).
 */
export function formatFixedPayAmount(raw: string): string {
  const num = Number(raw)
  if (!Number.isFinite(num)) return raw
  const trimmed = raw.trim()
  const dotIndex = trimmed.indexOf('.')
  if (dotIndex >= 0 && trimmed.length - dotIndex - 1 > 2) {
    return trimmed
  }
  return num.toFixed(2)
}
