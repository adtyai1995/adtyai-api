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
import { z } from 'zod'

import type { AdminGroup } from '@/features/groups/api'
import type {
  ModelProbeGroupConfig,
  ModelProbeResponseData,
  ModelProbeType,
} from '@/features/model-status/api'
import { pickContentText, type ContentLang } from '@/lib/adty-lang'
import { api, type ApiResponse } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  monitorSlug,
  missingRegion,
  type OfficialSource,
} from './model-probe-sources'

export interface EditableProbeGroup {
  localId: string
  implicitId?: boolean
  autoSource?: boolean
  legacy?: Pick<
    ModelProbeGroupConfig,
    'url' | 'slug' | 'monitorMap' | 'models' | 'probeModel'
  >
  groupId: string
  categoryName: string
  platform: string
  monitorMode: NonNullable<ModelProbeGroupConfig['monitorMode']>
  sourceId: string
  trafficScope: NonNullable<ModelProbeGroupConfig['trafficScope']>
  probeType: ModelProbeType | ''
  probeModel: string
  enabled: boolean
  description: string
}

export interface ProbeResultSummary {
  probed: number
  up: number
  down: number
  hasCounts: boolean
}

export const MAX_GROUPS = 50

export function usesSource(mode: EditableProbeGroup['monitorMode']) {
  return mode === 'official' || mode === 'hybrid'
}

export function usesTraffic(mode: EditableProbeGroup['monitorMode']) {
  return mode === 'traffic' || mode === 'hybrid'
}

function allowsLegacyScope(group: EditableProbeGroup): boolean {
  return (
    group.monitorMode === 'official' ||
    (usesTraffic(group.monitorMode) && group.trafficScope === 'group')
  )
}

// Only a previously enabled, model-less target can keep its historical scope.
// Re-adding the same group in a draft still needs a fresh selection.
export function canKeepMissingModel(
  group: EditableProbeGroup,
  baseline: EditableProbeGroup[]
): boolean {
  return (
    !group.probeModel &&
    allowsLegacyScope(group) &&
    baseline.some(
      (original) =>
        original.localId === group.localId &&
        original.groupId === group.groupId &&
        original.enabled &&
        !original.probeModel &&
        allowsLegacyScope(original)
    )
  )
}

export function parseProbeType(value: unknown): ModelProbeType | '' {
  if (value === 'text' || value === 'image') return value
  return ''
}

export function parseGroups(
  raw: string | ModelProbeGroupConfig[]
): EditableProbeGroup[] {
  try {
    const parsed: unknown =
      typeof raw === 'string' ? JSON.parse(raw || '[]') : raw
    if (!Array.isArray(parsed)) return []
    return parsed
      .filter(
        (item): item is ModelProbeGroupConfig =>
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
          legacy: {
            url: item.url,
            slug: item.slug,
            monitorMap: item.monitorMap,
            models: legacyModels,
            probeModel,
          },
          localId: `group-${idx}-${String(item.groupId ?? item.categoryName ?? idx)}`,
          groupId: item.groupId?.trim() || item.categoryName?.trim() || '',
          implicitId: !item.groupId?.trim(),
          categoryName:
            typeof item.categoryName === 'string'
              ? item.categoryName.trim()
              : '',
          platform:
            typeof item.platform === 'string' ? item.platform.trim() : '',
          monitorMode:
            item.monitorMode === 'active' ||
            item.monitorMode === 'official' ||
            item.monitorMode === 'hybrid'
              ? item.monitorMode
              : 'traffic',
          sourceId:
            typeof item.sourceId === 'string' ? item.sourceId.trim() : '',
          trafficScope:
            item.trafficScope === 'group' || (!item.trafficScope && !probeModel)
              ? 'group'
              : 'model',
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

// Saving only sources can change an inferred legacy binding. Keep local edits
// to other fields, but never combine two different edits to the same binding.
export function rebaseSourceBindings(
  baseline: EditableProbeGroup[],
  draft: EditableProbeGroup[],
  saved: EditableProbeGroup[],
  sources: OfficialSource[]
): EditableProbeGroup[] | undefined {
  if (baseline.length !== saved.length) return
  const merged = draft.map((group) => {
    if (
      !group.autoSource ||
      sources.some(
        (source) =>
          source.id === group.sourceId && source.enabled && source.presetMatch
      )
    ) {
      return group
    }
    return {
      ...group,
      monitorMode: 'traffic' as const,
      sourceId: '',
      autoSource: false,
    }
  })
  for (const previous of baseline) {
    const next = saved.find((group) => group.groupId === previous.groupId)
    if (!next) return
    const pos = merged.findIndex((group) => group.groupId === previous.groupId)
    if (pos < 0) continue // Deleted in the draft.
    const edited = merged[pos]
    if (edited === previous) {
      merged[pos] = next
      continue
    }
    const changed =
      next.monitorMode !== previous.monitorMode ||
      next.sourceId !== previous.sourceId
    if (!changed) continue
    if (
      edited.monitorMode === previous.monitorMode &&
      edited.sourceId === previous.sourceId
    ) {
      merged[pos] = {
        ...edited,
        monitorMode: next.monitorMode,
        sourceId: next.sourceId,
        autoSource: false,
      }
    } else if (
      edited.monitorMode !== next.monitorMode ||
      edited.sourceId !== next.sourceId
    ) {
      return
    }
  }
  return merged
}

// The server falls back to models[0]. Replacing or clearing the primary
// replaces the old list, otherwise validate exactly what we will send.
function configuredModels(group: EditableProbeGroup): string[] {
  const primary = group.probeModel.trim()
  if (!primary) return []
  if (group.legacy?.models?.length && primary === group.legacy.probeModel) {
    return group.legacy.models
  }
  return [primary]
}

export function unassignedSecondaryModels(
  group: EditableProbeGroup,
  assigned: string[]
) {
  return configuredModels(group).filter(
    (model) => model !== group.probeModel && !assigned.includes(model)
  )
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
    const { url, slug, monitorMap } = group.legacy ?? {}
    const payload: ModelProbeGroupConfig = {
      url,
      slug,
      monitorMap,
      categoryName,
      enabled: group.enabled,
      monitorMode: group.monitorMode,
      trafficScope: group.trafficScope,
      models: configuredModels(group),
    }
    if (
      trimmedGroupId &&
      (!group.implicitId || categoryName !== trimmedGroupId)
    ) {
      payload.groupId = trimmedGroupId
    }
    if (usesSource(group.monitorMode)) payload.sourceId = group.sourceId
    if (group.platform.trim()) {
      payload.platform = group.platform.trim().toLowerCase()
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
      if ('sent' in group) {
        if (!group.sent) continue
        probed++
        if (group.status === 'up') up++
        if (group.status === 'down') down++
      } else if (group.models && group.models.length > 0) {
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
  indexOffset = 0,
  suggestedSource?: string
): EditableProbeGroup {
  const displayName =
    pickContentText(adminGroup.names, contentLang) || adminGroup.id
  const desc = pickContentText(adminGroup.descs, contentLang).slice(0, 200)
  return {
    localId: `group-${Date.now()}-${indexOffset}-${adminGroup.id}`,
    groupId: adminGroup.id,
    categoryName: displayName.slice(0, 50),
    platform: '',
    monitorMode: suggestedSource ? 'official' : 'traffic',
    sourceId: suggestedSource ?? '',
    autoSource: !!suggestedSource,
    trafficScope: 'model',
    probeType: '',
    probeModel: '',
    enabled: true,
    description: desc,
  }
}

export function sortSelectableModels(
  modelsByGroup: Record<string, string[]>,
  groupId: string,
  selectedModel: string
): string[] {
  const models = modelsByGroup[groupId] ?? []
  return [...models].sort((a, b) => {
    if (a === selectedModel) return -1
    if (b === selectedModel) return 1
    return a.localeCompare(b)
  })
}

const modelsByGroup = z.record(z.string(), z.array(z.string()))
const probeModelCatalog = z.object({
  assigned: modelsByGroup,
  active: modelsByGroup,
})
export type ProbeModelCatalog = z.infer<typeof probeModelCatalog>

export async function fetchAvailableProbeModels({
  signal,
}: {
  signal: AbortSignal
}): Promise<ProbeModelCatalog> {
  const res = await api.get<ApiResponse>('/api/uptime/probe/models', {
    params: { include_active: true },
    signal,
  })
  return probeModelCatalog.parse(requireServerSuccess(res.data).data)
}

export function modelsForMode(
  catalog: ProbeModelCatalog,
  mode: EditableProbeGroup['monitorMode']
): Record<string, string[]> {
  return mode === 'active' ? catalog.active : catalog.assigned
}

export function groupError(
  group: EditableProbeGroup,
  groups: EditableProbeGroup[],
  sources: OfficialSource[],
  catalog: ProbeModelCatalog | undefined,
  t: TFunction,
  baseline: EditableProbeGroup[] = []
): string | undefined {
  const index = groups.indexOf(group) + 1
  if (
    group.platform.trim() &&
    !monitorSlug.test(group.platform.trim().toLowerCase())
  ) {
    return t(
      'Use up to 64 lowercase letters, digits, hyphens or underscores. Start with a letter or digit.'
    )
  }
  if (!group.groupId && !group.categoryName.trim()) {
    return t('Group #{{index}} requires a group ID or display name', { index })
  }
  if (
    group.groupId &&
    groups.some((other) => other !== group && other.groupId === group.groupId)
  ) {
    return t('Group #{{index}} duplicates another monitored group', { index })
  }
  const key = group.groupId || group.categoryName.trim()
  const candidates = catalog && modelsForMode(catalog, group.monitorMode)[key]
  if (
    group.enabled &&
    group.monitorMode === 'active' &&
    catalog?.assigned[key]?.length &&
    !candidates?.length
  ) {
    return t(
      'No models in this group support active probes. Change the monitoring mode or assign a supported model.'
    )
  }
  if (
    group.enabled &&
    !group.probeModel &&
    !canKeepMissingModel(group, baseline)
  ) {
    return t('Select a monitoring model supported by this group.')
  }
  if (usesSource(group.monitorMode)) {
    const source = sources.find((item) => item.id === group.sourceId)
    if (!source) return t('Select an official source for this group.')
    const existing = baseline.some(
      (original) =>
        (original.groupId || original.categoryName.trim()) === key &&
        usesSource(original.monitorMode) &&
        original.sourceId === group.sourceId &&
        (original.enabled || !group.enabled)
    )
    if (!existing && !source.enabled) {
      return t('This official source is disabled.')
    }
    if (!existing && missingRegion(source)) {
      return t('Set a region on this source before binding it.')
    }
  }
  if (!group.enabled || !group.probeModel || !catalog) return
  const assigned = catalog.assigned[key]
  if (!assigned?.length) {
    return t('Group {{group}} has no assigned models', { group: key })
  }
  if (!candidates?.includes(group.probeModel)) {
    if (group.monitorMode === 'active' && assigned.includes(group.probeModel)) {
      return t(
        'This model does not support active probes in this group. Select another model or change the monitoring mode.'
      )
    }
    return t(
      'The selected model is no longer supported by this group. Select another model to resume probing.'
    )
  }
  const stale = unassignedSecondaryModels(group, assigned)
  if (stale.length) {
    return t('Unassigned models: {{models}}', { models: stale.join(', ') })
  }
}
