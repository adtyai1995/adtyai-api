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
import { formatQuotaWithCurrency } from '@/lib/currency'
import { parseUsdUnits, USD_SCALE_FACTOR } from '@/lib/money-bigint'
import { FIXED_QUOTA_PER_UNIT } from '@/stores/system-config-store'

export function parseUserQuotaAmount(raw: string): number | null {
  const units = parseUsdUnits(raw, { allowNegative: false })
  if (units === null) return null
  const scaled = units * BigInt(FIXED_QUOTA_PER_UNIT)
  if (scaled % USD_SCALE_FACTOR !== 0n) return null
  const quota = Number(scaled / USD_SCALE_FACTOR)
  return Number.isSafeInteger(quota) ? quota : null
}

/** Six USD places preserve the smallest quota unit in the user administration UI. */
export function formatUserQuota(
  quota: number,
  locale: string | undefined,
  showSymbol = true
): string {
  return formatQuotaWithCurrency(quota, {
    digitsLarge: 6,
    digitsSmall: 6,
    showSymbol,
    locale,
  })
}
