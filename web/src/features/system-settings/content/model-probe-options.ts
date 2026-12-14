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
import { z } from 'zod'

import type { ModelProbeGroupConfig } from '@/features/model-status/api'
import { api, type ApiResponse } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { MonitorSettings } from './model-probe-defaults'
import type { OfficialSource } from './model-probe-sources'

function integer(min: number, max: number) {
  return z.number().int().min(min).max(max)
}

export const monitorSchema = z.object({
  uptime_kuma_enabled: z.boolean(),
  official_status_enabled: z.boolean(),
  traffic_enabled: z.boolean(),
  active_probe_enabled: z.boolean(),
  official_status_interval_minutes: integer(1, 60),
  status_stale_minutes: integer(5, 360),
  status_min_samples: integer(1, 1000000),
  status_failure_threshold: integer(1, 18),
  status_recovery_threshold: integer(1, 20),
  model_probe_interval_minutes: integer(1, 60),
  image_probe_interval_minutes: integer(15, 360),
  model_probe_timeout_seconds: integer(5, 60),
})

export type MonitorValues = z.infer<typeof monitorSchema>
const fields = monitorSchema.keyof().options

export function monitorValues(settings: MonitorSettings): MonitorValues {
  return Object.fromEntries(
    fields.map((name) => [name, settings[`console_setting.${name}`]])
  ) as MonitorValues
}

export type MonitorSnapshot = {
  version: string
  values: Record<string, string>
  sources: OfficialSource[]
  groups: ModelProbeGroupConfig[]
}

export const monitorKey = ['model-probe', 'configuration'] as const
const endpoint = '/api/option/monitor'

export async function fetchMonitorOptions({ signal }: { signal: AbortSignal }) {
  const res = await api.get<ApiResponse<MonitorSnapshot>>(endpoint, { signal })
  return requireServerSuccess(res.data).data
}

export async function patchMonitorOptions(request: {
  expected_version: string
  values: Record<string, string>
}) {
  const res = await api.patch<ApiResponse<MonitorSnapshot>>(endpoint, request)
  return requireServerSuccess(res.data).data
}

export function monitorUpdates(
  values: MonitorValues,
  saved: MonitorValues,
  groups?: string
) {
  const changes: Record<string, string> = {}
  if (groups !== undefined) {
    changes['console_setting.uptime_kuma_groups'] = groups
  }
  for (const name of fields) {
    if (values[name] !== saved[name]) {
      changes[`console_setting.${name}`] = String(values[name])
    }
  }
  return changes
}
