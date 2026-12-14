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

import type {
  ModelProbeGroupConfig,
  ModelProbeHealth,
  ModelProbeTrafficScope,
  TrafficDataStatus,
} from '@/features/model-status/api'
import { api, type ApiResponse } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export const sourcesKey = ['model-probe', 'sources'] as const
export const statisticsKey = ['model-probe', 'statistics'] as const
export const sourceFormats = ['statuspage', 'json', 'rss', 'cloud'] as const

const required = z.string().trim().min(1, 'This field is required')
export const monitorSlug = /^[a-z0-9][a-z0-9_-]{0,63}$/
const slug = required.regex(
  monitorSlug,
  'Use up to 64 lowercase letters, digits, hyphens or underscores. Start with a letter or digit.'
)
const statusPath = /^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*$/
const statusValues = new Set([
  'operational',
  'degraded',
  'partial_outage',
  'major_outage',
  'maintenance',
  'unknown',
])
const url = z
  .string()
  .trim()
  .refine((value) => {
    if (!URL.canParse(value)) return false
    const parsed = new URL(value)
    return (
      parsed.protocol === 'https:' &&
      !parsed.username &&
      !parsed.password &&
      !parsed.port &&
      !parsed.hash
    )
  }, 'Enter an HTTPS URL without credentials.')

const sourceSchema = z.object({
  id: slug,
  platform: slug,
  name: required,
  url,
  pageUrl: z
    .string()
    .trim()
    .refine(
      (value) => !value || url.safeParse(value).success,
      'Enter an HTTPS URL without credentials.'
    ),
  format: z.enum(sourceFormats),
  component: z.string().trim(),
  region: z.string().trim(),
  statusPath: z.string().trim(),
  uptimePath: z.string().trim(),
  uptimePeriod: z.string().trim(),
  statusMap: z.record(z.string(), z.string()),
  intervalMinutes: z.number().int().min(0).max(60),
  enabled: z.boolean(),
})

export const sourceFormSchema = sourceSchema.extend({
  statusMap: z.string().transform((text, ctx) => {
    try {
      const parsed = sourceSchema.shape.statusMap.safeParse(
        JSON.parse(text.trim() || '{}')
      )
      if (parsed.success) return parsed.data
    } catch {
      /* Show the same field error for malformed JSON and invalid values. */
    }
    ctx.addIssue({
      code: 'custom',
      message: 'Use a JSON object with string values.',
    })
    return z.NEVER
  }),
})

export function approvedSourceSchema(hosts: string[]) {
  return sourceFormSchema.superRefine((source, ctx) => {
    const invalid = (field: keyof typeof source, message: string) =>
      ctx.addIssue({ code: 'custom', path: [field], message })
    for (const field of ['url', 'pageUrl'] as const) {
      const value = source[field]
      if (
        value &&
        URL.canParse(value) &&
        !hosts.includes(new URL(value).hostname)
      ) {
        invalid(field, 'Use an approved HTTPS status host')
      }
    }
    if (
      (source.format === 'statuspage' || source.format === 'cloud') &&
      !source.component
    ) {
      invalid('component', 'Select a service component')
    }
    if (source.format !== 'json') return
    if (!statusPath.test(source.statusPath)) {
      invalid('statusPath', 'Enter a dot-separated field path.')
    }
    if (source.uptimePath && !statusPath.test(source.uptimePath)) {
      invalid('uptimePath', 'Enter a dot-separated field path.')
    }
    if (source.uptimePath && !source.uptimePeriod) {
      invalid('uptimePeriod', 'Specify the period covered by the uptime value.')
    }
    if (
      Object.values(source.statusMap).some((value) => !statusValues.has(value))
    ) {
      invalid('statusMap', 'Invalid service status mapping')
    }
  })
}

export type OfficialSource = z.infer<typeof sourceSchema> & {
  requiresRegion?: boolean
  presetMatch?: boolean
  serverTime?: number
  validUntil?: number
  officialImpacts?: Record<string, number>
  lastCheckedAt?: number
  lastError?: string
  status?: ModelProbeHealth
}
export type SourceData = {
  suggestions?: Record<string, string>
  sources: OfficialSource[]
  allowedHosts: string[]
  groups: ModelProbeGroupConfig[]
}
export type GroupStatistics = {
  groupId: string
  trafficScope: ModelProbeTrafficScope
  probeModel: string
  success: number
  failure: number
  trafficDataStatus: TrafficDataStatus
}

export function supportsRegion(format: OfficialSource['format']) {
  return format === 'cloud' || format === 'rss'
}

export function missingRegion(source: OfficialSource) {
  return (
    (source.requiresRegion || source.format === 'cloud') &&
    !source.region.trim()
  )
}

export function canBindSource(source: OfficialSource) {
  return source.enabled && !missingRegion(source)
}

export function sourceConfig(
  source?: OfficialSource
): z.infer<typeof sourceSchema> {
  return {
    id: source?.id ?? '',
    name: source?.name ?? '',
    platform: source?.platform ?? '',
    url: source?.url ?? '',
    pageUrl: source?.pageUrl ?? '',
    format: source?.format ?? 'statuspage',
    component: source?.component ?? '',
    region: source && supportsRegion(source.format) ? source.region : '',
    statusPath: source?.statusPath ?? '',
    uptimePath: source?.uptimePath ?? '',
    uptimePeriod: source?.uptimePeriod ?? '',
    statusMap: source?.statusMap ?? {},
    intervalMinutes: source?.intervalMinutes ?? 0,
    enabled: source?.enabled ?? true,
  }
}

// Only diagnostics for the exact saved source belong to this editor revision.
export function withDiagnostics(
  sources: OfficialSource[],
  diagnostics: SourceData
): SourceData {
  const presets = new Set<string>()
  const merged = sources.map((source) => {
    const match = diagnostics.sources.find((item) => item.id === source.id)
    if (
      !match ||
      JSON.stringify(sourceConfig(match)) !==
        JSON.stringify(sourceConfig(source))
    ) {
      return source
    }
    // A saved preset ID can be reused for another service. Only suggest
    // the same, enabled preset confirmed by both catalog responses.
    if (source.enabled && source.presetMatch && match.presetMatch) {
      presets.add(source.id)
    }
    return {
      ...source,
      status: match.status,
      serverTime: match.serverTime,
      validUntil: match.validUntil,
      officialImpacts: match.officialImpacts,
      lastError: match.lastError,
      lastCheckedAt: match.lastCheckedAt,
    }
  })
  return {
    ...diagnostics,
    sources: merged,
    suggestions: Object.fromEntries(
      Object.entries(diagnostics.suggestions ?? {}).filter(([, id]) =>
        presets.has(id)
      )
    ),
  }
}

export async function fetchSources({ signal }: { signal: AbortSignal }) {
  const res = await api.get<ApiResponse<SourceData>>('/api/uptime/sources', {
    signal,
  })
  return requireServerSuccess(res.data).data
}
export async function fetchStatistics({ signal }: { signal: AbortSignal }) {
  const res = await api.get<ApiResponse<GroupStatistics[]>>(
    '/api/uptime/statistics',
    { signal }
  )
  return requireServerSuccess(res.data).data
}
export async function testSource(source: OfficialSource) {
  const res = await api.post<
    ApiResponse<{ status: ModelProbeHealth; time: number }>
  >('/api/uptime/sources/test', sourceConfig(source))
  return requireServerSuccess(res.data).data
}
export async function syncSource(id: string) {
  const res = await api.post<ApiResponse>('/api/uptime/sources/sync', { id })
  return requireServerSuccess(res.data)
}
