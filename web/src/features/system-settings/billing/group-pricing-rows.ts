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
import * as z from 'zod'

import { safeJsonParse } from '../utils/json-parser'

export function validGroupRatio(value: string): boolean {
  if (!value.trim()) return false
  const ratio = Number(value)
  if (!Number.isFinite(ratio) || ratio < 0 || ratio > 1e18) return false
  // A nonzero coefficient must not underflow to a free price.
  return ratio !== 0 || /^0*\.?0+(?:e[+-]?\d+)?$/i.test(value)
}

export const groupPricingSchema = z.object({
  rows: z.array(
    z.object({
      id: z.string(),
      ratio: z.string().refine(validGroupRatio),
      description: z.string(),
    })
  ),
})

export type GroupFormValues = z.infer<typeof groupPricingSchema>
export type GroupPricingRow = GroupFormValues['rows'][number]

function parseRatioMap(value: string): Record<string, number> {
  return safeJsonParse<Record<string, number>>(value, {
    fallback: {},
    silent: true,
  })
}

function parseUsableMap(value: string): Record<string, string> {
  return safeJsonParse<Record<string, string>>(value, {
    fallback: {},
    silent: true,
  })
}

// Ignore legacy "auto" entries if present in old database options.
const LEGACY_AUTO_GROUP_KEY = 'auto'

export function buildGroupPricingRows(
  groupRatio: string,
  userUsableGroups: string
): GroupPricingRow[] {
  const ratioMap = parseRatioMap(groupRatio)
  const usableMap = parseUsableMap(userUsableGroups)
  const ids = new Set([...Object.keys(ratioMap), ...Object.keys(usableMap)])
  ids.delete(LEGACY_AUTO_GROUP_KEY)

  return [...ids].map((id) => ({
    id,
    ratio: String(ratioMap[id] ?? 1),
    description: String(usableMap[id] ?? ''),
  }))
}
