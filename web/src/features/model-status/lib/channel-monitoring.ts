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
import type { ModelProbeGroupResult, ModelProbeHealth } from '../api'

export const MONITOR_HOUR_MS = 3_600_000

export function currentMonitorHour(now = Date.now()): number {
  return Math.floor(now / MONITOR_HOUR_MS)
}

/** Deterministic per-group hourly success rate within 98.00%–99.90%. */
export function simulatedUptime(groupKey: string, hour: number): number {
  let seed = 0
  for (let i = 0; i < groupKey.length; i++) {
    seed = (seed * 31 + groupKey.charCodeAt(i)) >>> 0
  }
  const step = 1 + (seed % 190)
  return (9800 + ((seed + hour * step) % 191)) / 10000
}

/** Only provider readings describe status. User-facing success rates update hourly per group. */
export function resolveMonitoring(
  group: ModelProbeGroupResult,
  groupKey = '',
  hour = currentMonitorHour()
) {
  const { monitorMode, officialDataStatus } = group
  let officialStatus: ModelProbeHealth = 'unknown'
  if (
    (monitorMode === 'official' || monitorMode === 'hybrid') &&
    (!officialDataStatus || officialDataStatus === 'available')
  ) {
    officialStatus = group.officialStatus ?? 'unknown'
  }
  return {
    officialStatus,
    uptime: simulatedUptime(groupKey, hour),
  }
}
