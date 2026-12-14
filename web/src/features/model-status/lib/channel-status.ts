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
  ModelProbeHealth,
  ModelProbeLatencyKind,
  ModelProbeTrafficScope,
  ModelProbePlatform,
  ModelProbeType,
} from '@/features/model-status/api'
import dayjs, { formatShanghai } from '@/lib/dayjs'

import {
  type ChannelReading,
  hasGroupSnapshot,
  hasReading,
  nonNegative,
  resolveMonitoring,
} from './channel-monitoring'

export type ChannelPlatformFilter = ModelProbePlatform | null

export type ChannelSortKey = 'ratio' | 'uptime' | 'avgPingMs' | 'status'

export type ChannelSortDirection = 'asc' | 'desc'

export type AggregateHealthState =
  | 'operational'
  | 'officialFallback'
  | 'conflict'
  | 'error'
  | 'partial'
  | 'disrupted'
  | 'maintenance'
  | 'unknown'

export interface ChannelPlatformMeta {
  id: ModelProbePlatform
  labelKey: string
  lobeIcon: string | null
}

const FALLBACK_PLATFORM_META: ChannelPlatformMeta = {
  id: 'other',
  labelKey: 'Other',
  lobeIcon: null,
}

export const CHANNEL_PLATFORMS: readonly ChannelPlatformMeta[] = [
  { id: 'anthropic', labelKey: 'Anthropic', lobeIcon: 'Claude.Color' },
  { id: 'openai', labelKey: 'OpenAI', lobeIcon: 'OpenAI' },
  { id: 'gemini', labelKey: 'Gemini', lobeIcon: 'Gemini.Color' },
  { id: 'zhipu', labelKey: 'Zhipu GLM', lobeIcon: 'Zhipu.Color' },
  { id: 'deepseek', labelKey: 'DeepSeek', lobeIcon: 'DeepSeek.Color' },
  { id: 'moonshot', labelKey: 'Moonshot', lobeIcon: 'Moonshot' },
  { id: 'xai', labelKey: 'xAI', lobeIcon: 'XAI' },
  { id: 'azure', labelKey: 'Azure', lobeIcon: 'Azure.Color' },
  FALLBACK_PLATFORM_META,
] as const

const PLATFORM_META_BY_ID = new Map<ModelProbePlatform, ChannelPlatformMeta>(
  CHANNEL_PLATFORMS.map((platform) => [platform.id, platform])
)

export const AUTO_REFRESH_INTERVAL_OPTIONS = [30, 60, 120, 0] as const

export type AutoRefreshInterval = (typeof AUTO_REFRESH_INTERVAL_OPTIONS)[number]

export const DEFAULT_SORT_DIRECTIONS: Record<
  ChannelSortKey,
  ChannelSortDirection
> = {
  ratio: 'asc',
  uptime: 'desc',
  avgPingMs: 'asc',
  status: 'asc',
}

export type ChannelStatusCardItem = ReturnType<typeof resolveMonitoring> & {
  key: string
  index: number
  groupId?: string
  displayName: string
  description?: string
  platform: ModelProbePlatform
  probeType: ModelProbeType
  probeModel: string
  groupRatio: number | null
  status: 'up' | 'down' | 'unknown'
  trafficScope?: ModelProbeTrafficScope
  officialName?: string
  officialPeriod?: string
  latencyKind?: ModelProbeLatencyKind
}

export function isKnownPlatform(value: unknown): value is ModelProbePlatform {
  return typeof value === 'string' && value.trim().length > 0
}

export function getPlatformMeta(
  platform: ModelProbePlatform
): ChannelPlatformMeta {
  return (
    PLATFORM_META_BY_ID.get(platform) ?? {
      id: platform,
      labelKey: platform,
      lobeIcon: null,
    }
  )
}

export function inferChannelPlatform(
  probeModel: string,
  categoryName: string,
  groupId?: string
): ModelProbePlatform {
  const haystack =
    `${probeModel} ${categoryName} ${groupId ?? ''}`.toLowerCase()
  if (haystack.includes('azure')) return 'azure'
  if (haystack.includes('claude') || haystack.includes('anthropic')) {
    return 'anthropic'
  }
  if (
    haystack.includes('gemini') ||
    haystack.includes('imagen') ||
    haystack.includes('veo')
  ) {
    return 'gemini'
  }
  if (
    haystack.includes('glm') ||
    haystack.includes('zhipu') ||
    haystack.includes('cogview') ||
    haystack.includes('智谱')
  ) {
    return 'zhipu'
  }
  if (haystack.includes('deepseek')) return 'deepseek'
  if (haystack.includes('moonshot') || haystack.includes('kimi')) {
    return 'moonshot'
  }
  if (haystack.includes('grok') || /\bxai\b/.test(haystack)) return 'xai'
  if (
    haystack.includes('gpt') ||
    haystack.includes('openai') ||
    haystack.includes('chatgpt') ||
    haystack.includes('dall-e') ||
    haystack.includes('sora') ||
    /\bo[134](-|$)/.test(haystack)
  ) {
    return 'openai'
  }
  return 'other'
}

export function resolveChannelCard(
  group: ChannelReading,
  index: number,
  resolveGroupName: (id: string) => string
): ChannelStatusCardItem {
  // Older responses only identified the primary model by its position.
  // A current response without a probe model can still list secondary models.
  const legacyModelName =
    !hasGroupSnapshot(group) && !group.statusLabel
      ? (group.models?.[0]?.model ?? group.monitors?.[0]?.name)
      : undefined
  const probeModel = group.probeModel?.trim() || legacyModelName?.trim() || ''
  const groupId = group.groupId?.trim() || undefined
  const localizedName = groupId ? resolveGroupName(groupId) : ''
  let displayName =
    group.categoryName?.trim() || groupId || `Group ${index + 1}`
  if (
    groupId &&
    localizedName &&
    localizedName !== groupId &&
    localizedName !== '—'
  ) {
    displayName = localizedName
  }

  const supplied = group.platform?.trim()
  const platform = supplied
    ? (PLATFORM_META_BY_ID.get(supplied.toLowerCase())?.id ?? supplied)
    : inferChannelPlatform(probeModel, displayName, groupId)
  const monitoring = resolveMonitoring(group, probeModel)
  let status: ChannelStatusCardItem['status'] = 'unknown'
  if (monitoring.health === 'operational') status = 'up'
  else if (hasReading(monitoring.health)) status = 'down'

  return {
    key: groupId || group.categoryName || `group-${index}`,
    index,
    groupId,
    displayName,
    description: group.description?.trim() || undefined,
    platform,
    probeType: group.probeType ?? 'text',
    probeModel,
    groupRatio: nonNegative(group.groupRatio),
    status,
    ...monitoring,
    trafficScope: group.trafficScope,
    officialName: group.officialName?.trim(),
    officialPeriod: group.officialPeriod?.trim(),
    latencyKind: group.latencyKind,
  }
}

export function computeAggregateHealth(
  items: ChannelStatusCardItem[]
): AggregateHealthState {
  if (items.length === 0) return 'unknown'
  const conflict = items.some(
    (item) =>
      item.monitorMode === 'hybrid' &&
      item.health === 'operational' &&
      [item.officialStatus, item.trafficStatus].some(
        (status) => hasReading(status) && status !== 'operational'
      )
  )
  if (items.every((item) => item.health === 'operational')) {
    if (conflict) return 'conflict'
    return items.some((item) => item.officialFallback)
      ? 'officialFallback'
      : 'operational'
  }
  if (items.every((item) => item.health === 'major_outage')) return 'disrupted'
  if (items.every((item) => item.health === 'maintenance')) return 'maintenance'
  const known = new Set(items.map((item) => item.health).filter(hasReading))
  if (
    known.size > 1 ||
    known.has('major_outage') ||
    known.has('partial_outage') ||
    known.has('degraded')
  ) {
    return 'partial'
  }
  if (conflict) return 'conflict'
  return known.has('maintenance') ? 'maintenance' : 'unknown'
}

export function formatLatency(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return '—'
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(2)}s`
  }
  return `${Math.round(ms)}ms`
}

export function formatSuccessRate(uptime: number | null | undefined): string {
  if (uptime == null || !Number.isFinite(uptime)) return '—'
  const clamped = Math.min(1, Math.max(0, uptime))
  return `${(clamped * 100).toFixed(2)}%`
}

export { formatGroupRatio } from '@/lib/group-quote'

export function formatCheckedTimestamp(
  value: string | number | null | undefined
): string {
  if (value == null || value === '') return '—'
  if (typeof value === 'number') {
    if (!Number.isFinite(value) || value <= 0) return '—'
    const ms = value > 1e12 ? value : value * 1000
    const parsed = dayjs(ms)
    return parsed.isValid() ? formatShanghai(ms, 'YYYY-MM-DD HH:mm:ss') : '—'
  }
  const trimmed = value.trim()
  if (!trimmed) return '—'
  const parsed = dayjs(trimmed)
  if (!parsed.isValid()) return trimmed
  return formatShanghai(trimmed, 'YYYY-MM-DD HH:mm:ss')
}

export function getSuccessRateToneClass(
  uptime: number | null | undefined
): string {
  if (uptime == null || !Number.isFinite(uptime)) {
    return 'text-muted-foreground'
  }
  if (uptime >= 0.95) return 'text-success'
  if (uptime >= 0.8) return 'text-warning'
  return 'text-destructive'
}

const HEALTH_RANK: Record<ModelProbeHealth, number | null> = {
  operational: 0,
  degraded: 1,
  maintenance: 2,
  partial_outage: 3,
  major_outage: 4,
  stale: null,
  unknown: null,
}

function compareNullableNumbers(
  a: number | null,
  b: number | null,
  direction: ChannelSortDirection
): number {
  if (a === null && b === null) return 0
  if (a === null) return 1
  if (b === null) return -1
  return direction === 'asc' ? a - b : b - a
}

export function sortChannelCards(
  items: ChannelStatusCardItem[],
  sortKey: ChannelSortKey,
  direction: ChannelSortDirection
): ChannelStatusCardItem[] {
  return [...items].sort((a, b) => {
    let diff = 0
    switch (sortKey) {
      case 'ratio':
        diff = compareNullableNumbers(a.groupRatio, b.groupRatio, direction)
        break
      case 'uptime':
        diff = compareNullableNumbers(a.uptime, b.uptime, direction)
        break
      case 'avgPingMs':
        diff = compareNullableNumbers(a.avgPingMs, b.avgPingMs, direction)
        break
      case 'status':
        diff = compareNullableNumbers(
          HEALTH_RANK[a.health],
          HEALTH_RANK[b.health],
          direction
        )
        break
    }
    if (diff !== 0) return diff
    return a.index - b.index
  })
}
