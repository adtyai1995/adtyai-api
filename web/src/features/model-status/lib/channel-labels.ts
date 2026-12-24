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
import type { TFunction } from 'i18next'

import type { ModelProbeHealth } from '../api'
import type { LatencyKind } from './channel-monitoring'

export function latencyLabel(kind: LatencyKind, t: TFunction): string {
  switch (kind) {
    case 'ttft':
      return t('Average TTFT')
    case 'response':
      return t('Average response time')
    case 'image':
      return t('Average image time')
    case 'task':
      return t('Average task time')
    case 'probe':
      return t('Average probe time')
    case 'mixed':
      return t('Average duration (mixed)')
    default:
      return t('Average latency')
  }
}

export const HEALTH_TONE = {
  operational: 'success',
  degraded: 'warning',
  partial_outage: 'warning',
  major_outage: 'danger',
  maintenance: 'info',
  unknown: 'neutral',
  stale: 'neutral',
} as const

export function healthLabel(health: ModelProbeHealth, t: TFunction): string {
  switch (health) {
    case 'operational':
      return t('Healthy')
    case 'degraded':
      return t('Degraded')
    case 'partial_outage':
      return t('Partial outage')
    case 'major_outage':
      return t('Major outage')
    case 'maintenance':
      return t('Maintenance')
    case 'stale':
      return t('Stale data')
    default:
      return t('No data')
  }
}

export function officialStatusLabel(
  health: ModelProbeHealth,
  t: TFunction
): string {
  switch (health) {
    case 'operational':
      return t('Running normally')
    case 'major_outage':
      return t('Service outage')
    case 'maintenance':
      return t('Under maintenance')
    default:
      return healthLabel(health, t)
  }
}
