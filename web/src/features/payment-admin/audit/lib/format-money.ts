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
import { formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'

export function formatAuditUsd(
  raw: string | number | undefined,
  locale: string | undefined
): string {
  const units = parseUsdUnits(String(raw ?? 0), { overflow: 'truncate' })
  if (units === null) return '—'
  const [whole, fraction] = formatUsdUnits(units, {
    minFractionDigits: 2,
  }).split('.')
  // Format the integer and separators locally, keeping the snapshot fraction exact.
  const parts = getCachedNumberFormat(locale, {
    minimumFractionDigits: 2,
  }).formatToParts(whole === '-0' ? -0 : BigInt(whole))
  const amount = parts
    .map((part) => (part.type === 'fraction' ? fraction : part.value))
    .join('')
  return `$${amount}`
}
