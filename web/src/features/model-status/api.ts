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

export type ModelProbePlatform =
  | 'openai'
  | 'anthropic'
  | 'gemini'
  | 'zhipu'
  | 'deepseek'
  | 'moonshot'
  | 'xai'
  | 'azure'
  | 'other'

export type ModelProbeType = 'text' | 'image'

export type ModelProbeStatusLabel = 'up' | 'degraded' | 'down' | 'unknown'

export interface ModelProbeHeartbeat {
  status: number
  time: string
  ping: number | null
}

interface ModelProbeMonitor {
  name: string
  uptime: number
  status: number
  group?: string
  heartbeats?: ModelProbeHeartbeat[]
}

export interface ModelProbeModelStatus {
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
  probeType?: ModelProbeType
  probeModel?: string
  groupRatio?: number | null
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
  probeType?: ModelProbeType
  probeModel?: string
  enabled?: boolean
  description?: string
  models?: string[]
}

export interface ModelProbeRequest {
  group_id?: string
  model?: string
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
  results?: ModelProbeGroupResult[]
}

export const MODEL_PROBE_STATUS_QUERY_KEY = ['model-probe', 'status'] as const

/** Fetch built-in model/image probe status across configured channel groups. */
export async function getModelProbeStatus() {
  const res = await api.get<{
    success: boolean
    data?: ModelProbeGroupResult[]
    message?: string
    message_key?: string
    message_params?: Record<string, unknown>
  }>('/api/uptime/status')
  return res.data
}

/** Trigger an immediate built-in connectivity probe (Root only). */
export async function triggerModelProbe(params?: ModelProbeRequest) {
  const body: ModelProbeRequest = {}
  if (params?.group_id?.trim()) {
    body.group_id = params.group_id.trim()
  }
  if (params?.model?.trim()) {
    body.model = params.model.trim()
  }
  const res = await api.post<{
    success: boolean
    data?: ModelProbeResponseData
    message?: string
    message_key?: string
    message_params?: Record<string, unknown>
  }>('/api/uptime/probe', body)
  return res.data
}
