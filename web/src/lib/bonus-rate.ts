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

const BONUS_RATE_DECIMAL_RE = /^(?:0(?:\.\d+)?|1(?:\.0+)?)$/

/** Validates a decimal recharge bonus rate string in [0, 1] (e.g. "0.05" = 5%). */
export function isValidBonusRateDecimal(raw: string): boolean {
  const trimmed = raw.trim()
  if (!BONUS_RATE_DECIMAL_RE.test(trimmed)) {
    return false
  }
  const num = Number(trimmed)
  return Number.isFinite(num) && num >= 0 && num <= 1
}

/** Formats a rate already expressed as a percentage. */
export function formatBonusRatePercent(raw?: string | number): string | null {
  const percent = Number(raw)
  if (!Number.isFinite(percent) || percent <= 0) return null
  const rounded = Number(percent.toFixed(6))
  return rounded > 0 ? String(rounded) : null
}

/**
 * Formats a decimal recharge bonus rate in [0, 1] as an inline preview label
 * (e.g. "0.05" -> "= 5%"), returning "" when invalid.
 */
export function formatBonusRateDecimalPreview(raw: string): string {
  const trimmed = raw.trim()
  if (!isValidBonusRateDecimal(trimmed)) return ''
  return `= ${formatBonusRatePercent(Number(trimmed) * 100) ?? '0'}%`
}
