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

import type {
  ModelProbeHealth,
  MonitorDataStatus,
  TrafficDataStatus,
  ModelProbeLatencyKind,
  ModelProbeSource,
  ModelProbeTrafficScope,
} from '../api'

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

export function sourceLabel(
  source: ModelProbeSource,
  t: TFunction,
  scope?: ModelProbeTrafficScope
): string {
  switch (source) {
    case 'official':
      return t('Official')
    case 'traffic':
      if (scope === 'group') return t('Site traffic · group')
      if (scope === 'model') return t('Site traffic · model')
      return t('Site traffic')
    case 'active':
      return t('Active probe')
    default:
      return t('Unknown source')
  }
}

export function latencyLabel(
  kind: ModelProbeLatencyKind | undefined,
  t: TFunction
): string {
  switch (kind) {
    case 'ttft':
      return t('Average TTFT')
    case 'response':
      return t('Average response time')
    case 'image':
      return t('Average image time')
    case 'task':
      return t('Average task time')
    case 'mixed':
      return t('Average duration (mixed)')
    default:
      return t('Average latency')
  }
}

export function monitorDataNote(
  source: 'official' | 'active',
  status: MonitorDataStatus | undefined,
  t: TFunction
): string {
  const official = source === 'official'
  switch (status) {
    case 'disabled':
      return official
        ? t('Official monitoring is off')
        : t('Active probes are off')
    case 'no_data':
      return official ? t('No official reading yet') : t('No probe result yet')
    case 'unavailable':
      return official
        ? t('Official status unavailable')
        : t('Probe results unavailable')
    default:
      return ''
  }
}

export function trafficDataNote(
  status: TrafficDataStatus,
  t: TFunction
): string {
  switch (status) {
    case 'disabled':
      return t('Site traffic monitoring is off')
    case 'unavailable':
      return t('Traffic statistics unavailable')
    case 'insufficient_samples':
      return t('Insufficient 24h samples')
    case 'no_data':
      return t('No site requests in the last 24h')
    case 'available':
      return ''
  }
}

export function hourlyOutcome(health: ModelProbeHealth, t: TFunction): string {
  switch (health) {
    case 'operational':
      return t('No failures this hour')
    case 'degraded':
      return t('Some failures, up to 20% this hour')
    case 'partial_outage':
      return t('Over 20% failed this hour, with some successes')
    case 'major_outage':
      return t('All failed this hour')
    default:
      return healthLabel(health, t)
  }
}
