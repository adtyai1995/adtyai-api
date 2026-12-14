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
import type {
  ModelProbeGroupResult,
  ModelProbeHealth,
  ModelProbeHeartbeat,
  ModelProbeMonitorMode,
  ModelProbeSource,
} from '../api'

/** A time-adjusted view of a snapshot. The query cache retains the server response. */
export type ChannelReading = ModelProbeGroupResult & {
  trafficExpired?: boolean
  activeExpired?: boolean
}

export function hasGroupSnapshot(group: ModelProbeGroupResult): boolean {
  return Boolean(
    group.monitorMode ||
    group.health ||
    group.statusReason ||
    group.officialStatus ||
    group.officialDataStatus ||
    group.activeDataStatus ||
    group.trafficStatus ||
    group.trafficDataStatus ||
    group.validUntil !== undefined ||
    group.trafficValidUntil !== undefined
  )
}

export function hasReading(health: ModelProbeHealth): boolean {
  return health !== 'unknown' && health !== 'stale'
}

export function binaryHealth(status?: number | string): ModelProbeHealth {
  if (status === 1 || status === 'up') return 'operational'
  if (status === 0 || status === 'down') return 'major_outage'
  return 'unknown'
}

function rate(value: number | null | undefined): number | null {
  if (value == null || !Number.isFinite(value) || value < 0 || value > 1) {
    return null
  }
  return value
}

export function nonNegative(value: number | null | undefined): number | null {
  if (value == null || !Number.isFinite(value) || value < 0) return null
  return value
}

function computeAvgPingFromHeartbeats(
  heartbeats: ModelProbeHeartbeat[]
): number | null {
  let sum = 0
  let count = 0
  for (const hb of heartbeats) {
    if (
      hb.status === 1 &&
      hb.ping != null &&
      Number.isFinite(hb.ping) &&
      hb.ping >= 0
    ) {
      sum += hb.ping
      count++
    }
  }
  if (count === 0) return null
  return sum / count
}

// Older payloads contain individual checks. Use the same failure bands as
// the server for history, but keep the latest check for current status.
export function legacyProbeHour(
  checks: ModelProbeHeartbeat[]
): ModelProbeHeartbeat | undefined {
  let successes = 0
  let failures = 0
  for (const check of checks) {
    if (check.status === 1) successes++
    if (check.status === 0) failures++
  }
  if (!successes && !failures) return undefined
  let health: ModelProbeHealth = 'operational'
  if (!successes) health = 'major_outage'
  else if (failures * 5 > successes + failures) health = 'partial_outage'
  else if (failures) health = 'degraded'
  return {
    time: checks[0].time,
    source: 'active',
    status: failures ? 0 : 1,
    health,
    ping: computeAvgPingFromHeartbeats(checks),
  }
}

// Only old probe responses have individual checks rather than hourly summaries.
// Select one record as a whole: a missing metric never borrows another row's value.
function legacyProbe(group: ModelProbeGroupResult, probeModel: string) {
  const model = group.models?.find((item) => item.model === probeModel)
  const monitor = group.monitors?.find((item) => item.name === probeModel)
  const row = hasGroupSnapshot(group) ? group : (model ?? monitor ?? group)
  const history = row.heartbeats ?? []
  let latest: ModelProbeHeartbeat | undefined
  for (const hb of history) {
    if (hb.status === 1 || hb.status === 0) latest = hb
  }
  const checked = 'lastCheckedAt' in row ? row.lastCheckedAt : null
  const lastCheckedAt =
    latest?.time || (row.heartbeats === undefined && checked) || null
  const summary =
    row.status ?? ('statusLabel' in row ? row.statusLabel : undefined)
  const health = binaryHealth(
    latest?.status ?? (lastCheckedAt ? summary : undefined)
  )
  const avgPingMs = 'avgPingMs' in row ? nonNegative(row.avgPingMs) : null
  return {
    legacy: true,
    monitorMode: 'active' as const,
    statusReason: 'active' as const,
    health,
    officialStatus: 'unknown' as const,
    officialDataStatus: undefined,
    activeDataStatus: undefined,
    officialUptime: null,
    trafficStatus: 'unknown' as const,
    trafficDataStatus: undefined,
    trafficExpired: false,
    activeExpired: false,
    officialFallback: false,
    uptime: hasReading(health) ? rate(row.uptime) : null,
    avgPingMs: hasReading(health)
      ? (avgPingMs ?? computeAvgPingFromHeartbeats(history))
      : null,
    heartbeats: history,
    lastCheckedAt,
  }
}

function sourceForMode(mode: ModelProbeMonitorMode): ModelProbeSource {
  return mode === 'hybrid' ? 'unknown' : mode
}

export function resolveMonitoring(group: ChannelReading, probeModel: string) {
  if (
    !group.monitorMode &&
    !group.health &&
    !group.statusReason &&
    !group.officialStatus &&
    !group.officialDataStatus &&
    !group.activeDataStatus &&
    !group.trafficStatus &&
    !group.trafficDataStatus &&
    group.trafficValidUntil === undefined &&
    group.validUntil === undefined
  ) {
    return legacyProbe(group, probeModel)
  }

  const monitorMode = group.monitorMode ?? 'active'
  let statusReason = group.statusReason ?? sourceForMode(monitorMode)
  const { officialDataStatus, activeDataStatus, trafficDataStatus } = group
  const hasOfficial =
    officialDataStatus === undefined || officialDataStatus === 'available'
  const hasActive =
    activeDataStatus === undefined || activeDataStatus === 'available'
  const hasTraffic =
    trafficDataStatus === undefined || trafficDataStatus === 'available'
  const stale = group.health === 'stale'
  let officialStatus =
    group.officialStatus ??
    (statusReason === 'official' ? group.health : undefined) ??
    'unknown'
  if (!hasOfficial) officialStatus = 'unknown'
  else if (stale && statusReason === 'official') officialStatus = 'stale'

  let trafficStatus =
    group.trafficStatus ??
    (statusReason === 'traffic' ? group.health : undefined) ??
    'unknown'
  // Confirmed failure streaks may precede the minimum sample count for rates.
  const sparseIncident =
    trafficDataStatus === 'insufficient_samples' &&
    (trafficStatus === 'degraded' ||
      trafficStatus === 'major_outage' ||
      trafficStatus === 'partial_outage')
  if (!hasTraffic && !sparseIncident) trafficStatus = 'unknown'
  else if (stale && statusReason === 'traffic') trafficStatus = 'stale'

  // validUntil belongs to the selected source. An expired traffic reading
  // must not invalidate an independently current provider report.
  let health = group.health ?? 'unknown'
  let lastCheckedAt = group.lastCheckedAt ?? null
  if (monitorMode === 'active') {
    if (!hasActive) health = 'unknown'
    else if (!group.health && lastCheckedAt) health = binaryHealth(group.status)
  } else if (monitorMode === 'official' || statusReason === 'official') {
    if (!group.health || !hasReading(officialStatus)) health = officialStatus
  } else if (monitorMode === 'traffic' || statusReason === 'traffic') {
    if (!group.health || !hasReading(trafficStatus)) health = trafficStatus
    if (monitorMode === 'hybrid' && stale && hasReading(officialStatus)) {
      statusReason = 'official'
      health = officialStatus
      // The timestamp on this snapshot describes the expired site reading.
      lastCheckedAt = null
    }
  } else {
    health = 'unknown'
  }
  const localMetrics =
    monitorMode === 'active'
      ? hasActive && !stale && !group.activeExpired
      : monitorMode !== 'official' && hasTraffic && !group.trafficExpired
  return {
    legacy: false,
    monitorMode,
    statusReason,
    health,
    officialFallback:
      monitorMode === 'hybrid' &&
      statusReason === 'official' &&
      hasReading(health),
    officialStatus,
    officialDataStatus,
    activeDataStatus,
    officialUptime: hasReading(officialStatus)
      ? rate(group.officialUptime)
      : null,
    trafficStatus,
    trafficDataStatus,
    trafficExpired: !!group.trafficExpired,
    activeExpired: !!group.activeExpired,
    uptime: localMetrics ? rate(group.uptime) : null,
    avgPingMs: localMetrics ? nonNegative(group.avgPingMs) : null,
    lastCheckedAt,
    heartbeats: group.heartbeats ?? [],
  }
}
