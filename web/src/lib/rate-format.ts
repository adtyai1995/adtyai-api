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
