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

import type { AdminGroup } from '@/features/groups/api'
import { isKnownPlatform } from '@/features/model-status/lib/channel-status'
import { getEnabledModels } from '@/features/channels/api'
import type {
  ModelProbeGroupConfig,
  ModelProbePlatform,
  ModelProbeResponseData,
  ModelProbeType,
} from '@/features/model-status/api'
import { getPricing } from '@/features/pricing/api'
import { pickContentText, type ContentLang } from '@/lib/adty-lang'

export interface EditableProbeGroup {
  localId: string
  groupId: string
  categoryName: string
  platform: ModelProbePlatform | ''
  probeType: ModelProbeType | ''
  probeModel: string
  enabled: boolean
  description: string
}

export interface ModelProbeSectionProps {
  enabled: boolean
  intervalMinutes: number
  imageIntervalMinutes: number
  timeoutSeconds: number
  data: string
}

export interface ProbeResultSummary {
  probed: number
  up: number
  down: number
  hasCounts: boolean
}

export interface ProbeValidationResult {
  error: string | null
  interval: number
  imageInterval: number
  timeout: number
}

export interface AvailableProbeModels {
  allModels: string[]
  byGroup: Record<string, string[]>
}

export const MAX_GROUPS = 50
export const DEFAULT_INTERVAL_MINUTES = 10
export const MIN_INTERVAL_MINUTES = 1
export const MAX_INTERVAL_MINUTES = 60
export const DEFAULT_IMAGE_INTERVAL_MINUTES = 60
export const MIN_IMAGE_INTERVAL_MINUTES = 15
export const MAX_IMAGE_INTERVAL_MINUTES = 360
export const DEFAULT_TIMEOUT_SECONDS = 15
export const MIN_TIMEOUT_SECONDS = 5
export const MAX_TIMEOUT_SECONDS = 60

export const MODEL_PROBE_OPTION_KEYS = {
  enabled: 'console_setting.uptime_kuma_enabled',
  intervalMinutes: 'console_setting.model_probe_interval_minutes',
  imageIntervalMinutes: 'console_setting.image_probe_interval_minutes',
  timeoutSeconds: 'console_setting.model_probe_timeout_seconds',
  groups: 'console_setting.uptime_kuma_groups',
} as const

export function clampInteger(
  value: number | undefined,
  fallback: number,
  min: number,
  max: number
): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) return fallback
  const rounded = Math.round(value)
  if (rounded < min || rounded > max) return fallback
  return rounded
}

export function formatIntervalInput(value: number | undefined): string {
  return String(
    clampInteger(
      value,
      DEFAULT_INTERVAL_MINUTES,
      MIN_INTERVAL_MINUTES,
      MAX_INTERVAL_MINUTES
    )
  )
}

export function formatImageIntervalInput(value: number | undefined): string {
  return String(
    clampInteger(
      value,
      DEFAULT_IMAGE_INTERVAL_MINUTES,
      MIN_IMAGE_INTERVAL_MINUTES,
      MAX_IMAGE_INTERVAL_MINUTES
    )
  )
}

export function formatTimeoutInput(value: number | undefined): string {
  return String(
    clampInteger(
      value,
      DEFAULT_TIMEOUT_SECONDS,
      MIN_TIMEOUT_SECONDS,
      MAX_TIMEOUT_SECONDS
    )
  )
}

export function buildModelProbeOptionEntries(params: {
  intervalDirty: boolean
  imageIntervalDirty: boolean
  timeoutDirty: boolean
  groupsDirty: boolean
  interval: number
  imageInterval: number
  timeout: number
  groups: EditableProbeGroup[]
  groupDisplayNames: Map<string, string>
}): Array<{ key: string; value: number | string }> {
  const entries: Array<{ key: string; value: number | string }> = []
  if (params.intervalDirty) {
    entries.push({
      key: MODEL_PROBE_OPTION_KEYS.intervalMinutes,
      value: params.interval,
    })
  }
  if (params.imageIntervalDirty) {
    entries.push({
      key: MODEL_PROBE_OPTION_KEYS.imageIntervalMinutes,
      value: params.imageInterval,
    })
  }
  if (params.timeoutDirty) {
    entries.push({
      key: MODEL_PROBE_OPTION_KEYS.timeoutSeconds,
      value: params.timeout,
    })
  }
  if (params.groupsDirty) {
    const serialized = serializeGroups(params.groups, params.groupDisplayNames)
    entries.push({
      key: MODEL_PROBE_OPTION_KEYS.groups,
      value: JSON.stringify(serialized),
    })
  }
  return entries
}

export function parseProbeType(value: unknown): ModelProbeType | '' {
  if (value === 'text' || value === 'image') return value
  return ''
}

export function parseGroups(raw: string): EditableProbeGroup[] {
  try {
    const parsed: unknown = JSON.parse(raw || '[]')
    if (!Array.isArray(parsed)) return []
    return parsed
      .filter(
        (item): item is Record<string, unknown> =>
          typeof item === 'object' && item !== null
      )
      .map((item, idx) => {
        const legacyModels = Array.isArray(item.models)
          ? item.models
              .filter((m): m is string => typeof m === 'string')
              .map((m) => m.trim())
              .filter(Boolean)
          : []
        const explicitProbeModel =
          typeof item.probeModel === 'string' ? item.probeModel.trim() : ''
        const probeModel = explicitProbeModel || legacyModels[0] || ''

        return {
          localId: `group-${idx}-${String(item.groupId ?? item.categoryName ?? idx)}`,
          groupId: typeof item.groupId === 'string' ? item.groupId.trim() : '',
          categoryName:
            typeof item.categoryName === 'string'
              ? item.categoryName.trim()
              : '',
          platform: isKnownPlatform(item.platform) ? item.platform : '',
          probeType: parseProbeType(item.probeType),
          probeModel,
          enabled: typeof item.enabled === 'boolean' ? item.enabled : true,
          description:
            typeof item.description === 'string' ? item.description.trim() : '',
        }
      })
  } catch {
    return []
  }
}

export function serializeGroups(
  groups: EditableProbeGroup[],
  groupDisplayNames: Map<string, string>
): ModelProbeGroupConfig[] {
  return groups.map((group) => {
    const trimmedGroupId = group.groupId.trim()
    const trimmedProbeModel = group.probeModel.trim()
    const fallbackName =
      (trimmedGroupId ? groupDisplayNames.get(trimmedGroupId) : undefined) ||
      trimmedGroupId
    const categoryName = group.categoryName.trim() || fallbackName
    const payload: ModelProbeGroupConfig = {
      categoryName,
      enabled: group.enabled,
      models: trimmedProbeModel ? [trimmedProbeModel] : [],
    }
    if (trimmedGroupId) {
      payload.groupId = trimmedGroupId
    }
    if (group.platform) {
      payload.platform = group.platform
    }
    if (group.probeType) {
      payload.probeType = group.probeType
    }
    if (trimmedProbeModel) {
      payload.probeModel = trimmedProbeModel
    }
    if (group.description.trim()) {
      payload.description = group.description.trim()
    }
    return payload
  })
}

export function summarizeProbeResult(
  data: ModelProbeResponseData | undefined
): ProbeResultSummary {
  if (!data) {
    return { probed: 0, up: 0, down: 0, hasCounts: false }
  }
  const hasExplicitCounts =
    typeof data.probed === 'number' ||
    typeof data.total === 'number' ||
    typeof data.up === 'number' ||
    typeof data.down === 'number'
  if (hasExplicitCounts) {
    const up = typeof data.up === 'number' ? data.up : 0
    const down = typeof data.down === 'number' ? data.down : 0
    let probed = up + down
    if (typeof data.probed === 'number') {
      probed = data.probed
    } else if (typeof data.total === 'number') {
      probed = data.total
    }
    return { probed, up, down, hasCounts: true }
  }
  if (Array.isArray(data.results)) {
    let probed = 0
    let up = 0
    let down = 0
    for (const group of data.results) {
      if (group.models && group.models.length > 0) {
        for (const item of group.models) {
          probed++
          if (item.status === 1) up++
          else if (item.status === 0) down++
        }
      } else if (typeof group.status === 'number') {
        probed++
        if (group.status === 1) up++
        else if (group.status === 0) down++
      }
    }
    return { probed, up, down, hasCounts: true }
  }
  return { probed: 0, up: 0, down: 0, hasCounts: false }
}

export function buildEditableGroupFromAdmin(
  adminGroup: AdminGroup,
  contentLang: ContentLang,
  groupModels: string[],
  indexOffset = 0
): EditableProbeGroup {
  const displayName =
    pickContentText(adminGroup.names, contentLang) || adminGroup.id
  const desc = pickContentText(adminGroup.descs, contentLang).slice(0, 200)
  return {
    localId: `group-${Date.now()}-${indexOffset}-${adminGroup.id}`,
    groupId: adminGroup.id,
    categoryName: displayName.slice(0, 50),
    platform: '',
    probeType: '',
    probeModel: groupModels[0] ?? '',
    enabled: true,
    description: desc,
  }
}

export function sortSelectableModels(
  groupModels: string[],
  allModels: string[],
  selectedModel: string,
  groupModelSet: Set<string>
): string[] {
  const merged = new Set<string>([
    ...groupModels,
    ...allModels,
    ...(selectedModel ? [selectedModel] : []),
  ])
  return [...merged].sort((a, b) => {
    const aSelected = a === selectedModel ? 0 : 1
    const bSelected = b === selectedModel ? 0 : 1
    if (aSelected !== bSelected) return aSelected - bSelected
    const aInGroup = groupModelSet.has(a) ? 0 : 1
    const bInGroup = groupModelSet.has(b) ? 0 : 1
    if (aInGroup !== bInGroup) return aInGroup - bInGroup
    return a.localeCompare(b)
  })
}

export async function fetchAvailableProbeModels(): Promise<AvailableProbeModels> {
  const [enabledRes, pricingRes] = await Promise.allSettled([
    getEnabledModels(),
    getPricing(),
  ])
  const all = new Set<string>()
  const byGroup = new Map<string, Set<string>>()

  if (
    enabledRes.status === 'fulfilled' &&
    enabledRes.value.success &&
    Array.isArray(enabledRes.value.data)
  ) {
    for (const name of enabledRes.value.data) {
      if (typeof name === 'string' && name.trim()) {
        all.add(name.trim())
      }
    }
  }

  if (
    pricingRes.status === 'fulfilled' &&
    pricingRes.value.success &&
    Array.isArray(pricingRes.value.data)
  ) {
    for (const item of pricingRes.value.data) {
      const modelName = item.model_name?.trim()
      if (!modelName) continue
      all.add(modelName)
      for (const gId of item.enable_groups ?? []) {
        if (!byGroup.has(gId)) {
          byGroup.set(gId, new Set<string>())
        }
        byGroup.get(gId)?.add(modelName)
      }
    }
  }

  const byGroupList: Record<string, string[]> = {}
  for (const [gId, modelSet] of byGroup.entries()) {
    byGroupList[gId] = [...modelSet].sort((a, b) => a.localeCompare(b))
  }

  return {
    allModels: [...all].sort((a, b) => a.localeCompare(b)),
    byGroup: byGroupList,
  }
}

export function validateProbeSettings(params: {
  intervalInput: string
  imageIntervalInput: string
  timeoutInput: string
  groups: EditableProbeGroup[]
  t: TFunction
}): ProbeValidationResult {
  const { intervalInput, imageIntervalInput, timeoutInput, groups, t } = params
  const parsedInterval = Number(intervalInput.trim())
  if (
    !Number.isInteger(parsedInterval) ||
    parsedInterval < MIN_INTERVAL_MINUTES ||
    parsedInterval > MAX_INTERVAL_MINUTES
  ) {
    return {
      error: t(
        'Probe interval must be a whole number between {{min}} and {{max}} minutes',
        { min: MIN_INTERVAL_MINUTES, max: MAX_INTERVAL_MINUTES }
      ),
      interval: DEFAULT_INTERVAL_MINUTES,
      imageInterval: DEFAULT_IMAGE_INTERVAL_MINUTES,
      timeout: DEFAULT_TIMEOUT_SECONDS,
    }
  }

  const parsedImageInterval = Number(imageIntervalInput.trim())
  if (
    !Number.isInteger(parsedImageInterval) ||
    parsedImageInterval < MIN_IMAGE_INTERVAL_MINUTES ||
    parsedImageInterval > MAX_IMAGE_INTERVAL_MINUTES
  ) {
    return {
      error: t(
        'Image probe interval must be a whole number between {{min}} and {{max}} minutes',
        { min: MIN_IMAGE_INTERVAL_MINUTES, max: MAX_IMAGE_INTERVAL_MINUTES }
      ),
      interval: parsedInterval,
      imageInterval: DEFAULT_IMAGE_INTERVAL_MINUTES,
      timeout: DEFAULT_TIMEOUT_SECONDS,
    }
  }

  const parsedTimeout = Number(timeoutInput.trim())
  if (
    !Number.isInteger(parsedTimeout) ||
    parsedTimeout < MIN_TIMEOUT_SECONDS ||
    parsedTimeout > MAX_TIMEOUT_SECONDS
  ) {
    return {
      error: t(
        'Probe timeout must be a whole number between {{min}} and {{max}} seconds',
        { min: MIN_TIMEOUT_SECONDS, max: MAX_TIMEOUT_SECONDS }
      ),
      interval: parsedInterval,
      imageInterval: parsedImageInterval,
      timeout: DEFAULT_TIMEOUT_SECONDS,
    }
  }

  if (groups.length > MAX_GROUPS) {
    return {
      error: t('Monitored groups cannot exceed {{count}} entries', {
        count: MAX_GROUPS,
      }),
      interval: parsedInterval,
      imageInterval: parsedImageInterval,
      timeout: parsedTimeout,
    }
  }

  const seenGroupIds = new Set<string>()
  for (const [idx, g] of groups.entries()) {
    const gId = g.groupId.trim()
    if (!gId && !g.categoryName.trim()) {
      return {
        error: t('Group #{{index}} requires a group ID or display name', {
          index: idx + 1,
        }),
        interval: parsedInterval,
        imageInterval: parsedImageInterval,
        timeout: parsedTimeout,
      }
    }
    if (gId) {
      if (seenGroupIds.has(gId)) {
        return {
          error: t('Group #{{index}} duplicates another monitored group', {
            index: idx + 1,
          }),
          interval: parsedInterval,
          imageInterval: parsedImageInterval,
          timeout: parsedTimeout,
        }
      }
      seenGroupIds.add(gId)
    }
  }

  return {
    error: null,
    interval: parsedInterval,
    imageInterval: parsedImageInterval,
    timeout: parsedTimeout,
  }
}
