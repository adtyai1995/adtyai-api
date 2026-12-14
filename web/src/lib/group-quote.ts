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
import type { UserGroupQuotes } from './api'

/** Team-only accounts already receive the team quote as their primary price. */
export function groupQuote(
  quotes: UserGroupQuotes | undefined,
  group: string,
  team: boolean
) {
  if (team && quotes?.price_scope !== 'team') {
    return quotes?.team_group_ratio?.[group]
  }
  return quotes?.data?.[group]?.ratio
}

// Preserve compact six-place labels at ordinary scales without showing a
// positive price as zero or rounding a small price up to the next micro-unit.
const tinyRatio = new Intl.NumberFormat('en-US', {
  maximumSignificantDigits: 14,
  useGrouping: false,
})
export function formatGroupRatio(ratio: number): string {
  return ratio > 0 && ratio < 0.0001
    ? tinyRatio.format(ratio)
    : String(Number(ratio.toFixed(6)))
}
