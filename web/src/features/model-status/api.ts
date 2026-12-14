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
import { api } from '@/lib/api'

export type ModelProbePlatform = string
export type ModelProbeMonitorMode = 'official' | 'traffic' | 'hybrid' | 'active'
export type ModelProbeTrafficScope = 'model' | 'group'
export type MonitorDataStatus =
  | 'disabled'
  | 'no_data'
  | 'unavailable'
  | 'available'
export type TrafficDataStatus = MonitorDataStatus | 'insufficient_samples'
export type ModelProbeSource = 'official' | 'traffic' | 'active' | 'unknown'
export type ModelProbeHealth =
  | 'operational'
  | 'degraded'
  | 'partial_outage'
  | 'major_outage'
  | 'maintenance'
  | 'unknown'
  | 'stale'
export type ModelProbeLatencyKind =
  | 'ttft'
  | 'response'
  | 'image'
  | 'task'
  | 'mixed'

export type ModelProbeType = 'text' | 'image'

type ModelProbeStatusLabel = 'up' | 'degraded' | 'down' | 'unknown'

export interface ModelProbeHeartbeat {
  status: number
  time: string
  ping: number | null
  health?: ModelProbeHealth
  source?: ModelProbeSource
}

interface ModelProbeMonitor {
  name: string
  uptime: number
  status: number
  group?: string
  heartbeats?: ModelProbeHeartbeat[]
}

interface ModelProbeModelStatus {
  model: string
  monitorName?: string
  status: number
  statusLabel: string
  uptime: number | null
  avgPingMs?: number | null
  lastCheckedAt?: string | number | null
  lastMessage?: string | null
  heartbeats: ModelProbeHeartbeat[]
}

export interface ModelProbeGroupResult {
  groupId?: string
  categoryName: string
  description?: string
  platform?: ModelProbePlatform
  monitorMode?: ModelProbeMonitorMode
  trafficScope?: ModelProbeTrafficScope
  probeType?: ModelProbeType
  probeModel?: string
  groupRatio?: number | null
  health?: ModelProbeHealth
  statusReason?: ModelProbeSource
  officialStatus?: ModelProbeHealth
  officialDataStatus?: MonitorDataStatus
  activeDataStatus?: MonitorDataStatus
  officialName?: string
  officialUptime?: number | null
  officialPeriod?: string
  trafficStatus?: ModelProbeHealth
  trafficDataStatus?: TrafficDataStatus
  /** Exclusive server deadline for the current reading, in Unix seconds. */
  serverTime?: number
  officialImpacts?: Record<string, number>
  activeMetricsValidUntil?: number
  validUntil?: number
  officialValidUntil?: number
  /** Exclusive deadline for the rolling 24h site metrics, in Unix seconds. */
  trafficValidUntil?: number
  latencyKind?: ModelProbeLatencyKind
  status?: number
  statusLabel?: ModelProbeStatusLabel
  uptime?: number | null
  avgPingMs?: number | null
  cacheHitRate?: number | null
  lastCheckedAt?: string | number | null
  heartbeats?: ModelProbeHeartbeat[]
  monitors?: ModelProbeMonitor[]
  models?: ModelProbeModelStatus[]
}

export interface ModelProbeGroupConfig {
  groupId?: string
  categoryName: string
  platform?: ModelProbePlatform
  monitorMode?: ModelProbeMonitorMode
  trafficScope?: ModelProbeTrafficScope
  probeType?: ModelProbeType
  probeModel?: string
  sourceId?: string
  enabled?: boolean
  description?: string
  models?: string[]
  url?: string
  slug?: string
  monitorMap?: Record<string, string>
}

export type ModelProbeRequest =
  | { expected_version: string; group_id: string; model: string; all?: never }
  | { expected_version: string; all: true; group_id?: never; model?: never }

export interface ProbeTargetResult {
  groupId: string
  model: string
  sent: boolean
  status: 'up' | 'down' | 'skipped' | 'unconfirmed'
}

export interface ModelProbeResponseData {
  probed?: number
  total?: number
  up?: number
  down?: number
  unknown?: number
  skipped?: number
  checked_at?: number
  group_id?: string
  duration_ms?: number
  partial?: boolean
  results?: ProbeTargetResult[] | ModelProbeGroupResult[]
}

export const MODEL_PROBE_STATUS_QUERY_KEY = ['model-probe', 'status'] as const

/** Fetch group health, source-specific metrics and hourly history. */
export async function getModelProbeStatus(signal?: AbortSignal) {
  const res = await api.get<{
    success: boolean
    data?: ModelProbeGroupResult[]
    message?: string
    message_key?: string
    message_params?: Record<string, unknown>
  }>('/api/uptime/status', { signal })
  return res.data
}

/** Trigger an immediate built-in connectivity probe (Root only). */
export async function triggerModelProbe(
  body: ModelProbeRequest,
  idempotencyKey: string
) {
  const res = await api.post<{
    success: boolean
    data?: ModelProbeResponseData
    message?: string
    message_key?: string
    message_params?: Record<string, unknown>
  }>('/api/uptime/probe', body, {
    headers: { 'Idempotency-Key': idempotencyKey },
  })
  return res.data
}
