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

import type { SystemInstance } from '../types'

const ONE_DECIMAL_OPTIONS: Intl.NumberFormatOptions = {
  maximumFractionDigits: 1,
}
const ZERO_DECIMAL_OPTIONS: Intl.NumberFormatOptions = {
  maximumFractionDigits: 0,
}

export function formatInstancePercent(value?: number): string {
  if (typeof value !== 'number' || Number.isNaN(value)) return '-'
  return `${getCachedNumberFormat(undefined, ONE_DECIMAL_OPTIONS).format(value)}%`
}

export function formatInstanceBytes(bytes?: number): string {
  if (typeof bytes !== 'number' || Number.isNaN(bytes)) return '-'
  if (bytes === 0) return '0 B'
  if (bytes < 0) return `-${formatInstanceBytes(-bytes)}`

  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const index = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    units.length - 1
  )
  const value = bytes / 1024 ** index
  const options = index === 0 ? ZERO_DECIMAL_OPTIONS : ONE_DECIMAL_OPTIONS
  return `${getCachedNumberFormat(undefined, options).format(value)} ${units[index]}`
}

export function getInstanceNodeName(instance: SystemInstance) {
  return instance.info?.node?.name || instance.node_name
}
