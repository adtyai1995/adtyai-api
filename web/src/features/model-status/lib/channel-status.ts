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
  ModelProbeHeartbeat,
  ModelProbePlatform,
  ModelProbeType,
} from '@/features/model-status/api'
import dayjs, { formatShanghai } from '@/lib/dayjs'

export type ChannelPlatformFilter = 'all' | ModelProbePlatform

export type ChannelSortKey = 'ratio' | 'uptime' | 'avgPingMs' | 'status'

export type ChannelSortDirection = 'asc' | 'desc'

export type AggregateHealthState =
  | 'operational'
  | 'partial'
  | 'disrupted'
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

export interface ChannelStatusCardItem {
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
  uptime: number | null
  avgPingMs: number | null
  lastCheckedAt: string | number | null
  heartbeats: ModelProbeHeartbeat[]
}

export function isKnownPlatform(value: unknown): value is ModelProbePlatform {
  return (
    typeof value === 'string' &&
    PLATFORM_META_BY_ID.has(value as ModelProbePlatform)
  )
}

export function getPlatformMeta(
  platform: ModelProbePlatform
): ChannelPlatformMeta {
  return PLATFORM_META_BY_ID.get(platform) ?? FALLBACK_PLATFORM_META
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

function normalizeFiniteNumber(
  value: number | null | undefined
): number | null {
  if (value == null || !Number.isFinite(value)) return null
  return value
}

export function resolveChannelCard(
  group: ModelProbeGroupResult,
  index: number,
  resolveGroupName: (id: string) => string
): ChannelStatusCardItem {
  // Older responses only identified the primary model by its position.
  // A current response without a probe model can still list secondary models.
  const legacyModelName =
    group.status === undefined && group.statusLabel === undefined
      ? (group.models?.[0]?.model ?? group.monitors?.[0]?.name)
      : undefined
  const probeModel = group.probeModel?.trim() || legacyModelName?.trim() || ''
  const primaryModel = group.models?.find((item) => item.model === probeModel)
  const primaryMonitor = group.monitors?.find(
    (item) => item.name === probeModel
  )

  const groupId = group.groupId?.trim() || undefined
  const localizedName = groupId ? resolveGroupName(groupId) : ''
  let displayName =
    group.categoryName?.trim() || groupId || `Group ${index + 1}`
  if (groupId && localizedName && localizedName !== groupId) {
    displayName = localizedName
  }

  const platform: ModelProbePlatform = isKnownPlatform(group.platform)
    ? group.platform
    : inferChannelPlatform(probeModel, displayName, groupId)

  const probeType: ModelProbeType =
    group.probeType === 'image' ? 'image' : 'text'

  const rawRatio = normalizeFiniteNumber(group.groupRatio)
  const groupRatio = rawRatio !== null && rawRatio >= 0 ? rawRatio : null

  const history =
    group.heartbeats ?? primaryModel?.heartbeats ?? primaryMonitor?.heartbeats
  const heartbeats =
    history?.filter((hb) => hb.status === 0 || hb.status === 1) ?? []
  const latest = heartbeats.at(-1)
  const checkedAt = group.lastCheckedAt ?? primaryModel?.lastCheckedAt
  const lastCheckedAt =
    latest?.time || (history === undefined ? checkedAt : null) || null
  const summaryCode =
    group.status ?? primaryModel?.status ?? primaryMonitor?.status
  const summaryLabel = group.statusLabel ?? primaryModel?.statusLabel
  const result =
    latest?.status ??
    (lastCheckedAt ? (summaryCode ?? summaryLabel) : undefined)
  let status: ChannelStatusCardItem['status'] = 'unknown'
  if (result === 1 || result === 'up') status = 'up'
  if (result === 0 || result === 'down') status = 'down'

  const rawUptime =
    status === 'unknown'
      ? null
      : normalizeFiniteNumber(
          group.uptime ?? primaryModel?.uptime ?? primaryMonitor?.uptime
        )
  const uptime = rawUptime !== null ? Math.min(1, Math.max(0, rawUptime)) : null

  const rawPing =
    status === 'unknown'
      ? null
      : normalizeFiniteNumber(group.avgPingMs ?? primaryModel?.avgPingMs)
  const avgPingMs =
    rawPing !== null && rawPing >= 0
      ? rawPing
      : computeAvgPingFromHeartbeats(heartbeats)

  return {
    key: groupId || group.categoryName || `group-${index}`,
    index,
    groupId,
    displayName,
    description: group.description?.trim() || undefined,
    platform,
    probeType,
    probeModel,
    groupRatio,
    status,
    uptime,
    avgPingMs,
    lastCheckedAt,
    heartbeats,
  }
}

export function computeAggregateHealth(
  items: ChannelStatusCardItem[]
): AggregateHealthState {
  if (items.length === 0) return 'unknown'
  let down = 0
  let up = 0
  for (const item of items) {
    if (item.status === 'down') down++
    if (item.status === 'up') up++
  }
  if (down === items.length) return 'disrupted'
  if (up === items.length) return 'operational'
  if (up > 0 && down > 0) return 'partial'
  return 'unknown'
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

export function formatGroupRatio(ratio: number): string {
  return String(Number(ratio.toFixed(6)))
}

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

function getStatusSortRank(
  status: ChannelStatusCardItem['status'],
  direction: ChannelSortDirection
): number {
  if (status === 'unknown') return 2
  const first = direction === 'asc' ? 'up' : 'down'
  return status === first ? 0 : 1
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
        diff =
          getStatusSortRank(a.status, direction) -
          getStatusSortRank(b.status, direction)
        break
    }
    if (diff !== 0) return diff
    return a.index - b.index
  })
}
