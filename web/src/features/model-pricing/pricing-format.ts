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
const DISPLAY_DECIMALS = 12
const SMALL_VALUE_DECIMALS = 20
const SNAP_DECIMALS = 8
const SNAP_EPSILON = 1e-12
const SNAP_MIN_ABS = 1e-9
const SNAP_MAX_ABS = 1e9

export function toNumberOrNull(value: unknown): number | null {
  if (
    value === '' ||
    value === null ||
    value === undefined ||
    value === false
  ) {
    return null
  }

  const num = Number(value)
  return Number.isFinite(num) ? num : null
}

export function parseJsonRecord<T = unknown>(
  value: string | undefined | null
): Record<string, T> {
  if (!value || value.trim() === '') return {}
  try {
    const parsed: unknown = JSON.parse(value.trim())
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {}
    }
    return parsed as Record<string, T>
  } catch {
    return {}
  }
}

export function parseJsonRecordOrNull<T = unknown>(
  value: string | undefined | null
): Record<string, T> | null {
  if (!value || value.trim() === '') return {}
  try {
    const parsed: unknown = JSON.parse(value.trim())
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    return parsed as Record<string, T>
  } catch {
    return null
  }
}

function roundToDecimals(value: number, decimals: number): number {
  const factor = 10 ** decimals
  return Math.round(value * factor) / factor
}

function snapFloatDrift(value: number): number {
  const abs = Math.abs(value)
  if (abs === 0 || abs < SNAP_MIN_ABS || abs >= SNAP_MAX_ABS) {
    return value
  }
  const tolerance = Math.max(SNAP_EPSILON, abs * Number.EPSILON * 8)

  for (let decimals = 0; decimals <= SNAP_DECIMALS; decimals += 1) {
    const rounded = roundToDecimals(value, decimals)
    if (Math.abs(value - rounded) <= tolerance) {
      return rounded
    }
  }

  return value
}

export function formatPricingNumber(value: unknown): string {
  const num = toNumberOrNull(value)
  if (num === null) return ''
  if (num === 0) return '0'

  const normalized = snapFloatDrift(num)
  const decimals =
    Math.abs(normalized) < SNAP_MIN_ABS
      ? SMALL_VALUE_DECIMALS
      : DISPLAY_DECIMALS
  const formatted = normalized
    .toFixed(decimals)
    .replace(/(?:\.0+|(\.\d*?[1-9])0+)$/, '$1')
  return formatted === '-0' ? '0' : formatted
}
