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
import type { VisibilityState } from '@tanstack/react-table'

import type { PricingMode } from '@/features/model-pricing/model-pricing-core'
import {
  buildModelRow,
  isBasePricingUnset,
  type ModelRow,
} from '@/features/model-pricing/model-pricing-snapshots'
import {
  PRICING_KEYS,
  pricingRows,
  type PricingOptions,
} from '@/features/model-pricing/pricing'
import { splitPluginBillingExprKey } from '@/features/pricing/lib/plugin-pricing'

import type { ModelRatioData } from './model-pricing-sheet'
import { TASK_PRICING_MODE_FILTER } from './model-ratio-table-columns'

function parseJsonRecord<T = unknown>(raw: string): Record<string, T> {
  if (!raw || !raw.trim()) return {}
  try {
    const parsed: unknown = JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, T>
    }
    return {}
  } catch {
    return {}
  }
}

const COLUMN_VISIBILITY_STORAGE_KEY = 'model-ratio-column-visibility'

const DEFAULT_COLUMN_VISIBILITY: VisibilityState = {
  cacheRatio: false,
  createCacheRatio: false,
  imageRatio: false,
  audioRatio: false,
  audioCompletionRatio: false,
}

export function readColumnVisibility(): VisibilityState {
  try {
    const saved = window.localStorage.getItem(COLUMN_VISIBILITY_STORAGE_KEY)
    if (!saved) return { ...DEFAULT_COLUMN_VISIBILITY }
    const parsed: unknown = JSON.parse(saved)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as VisibilityState
    }
    return { ...DEFAULT_COLUMN_VISIBILITY }
  } catch {
    return { ...DEFAULT_COLUMN_VISIBILITY }
  }
}

export function writeColumnVisibility(visibility: VisibilityState): void {
  try {
    window.localStorage.setItem(
      COLUMN_VISIBILITY_STORAGE_KEY,
      JSON.stringify(visibility)
    )
  } catch {
    // Ignore storage write failures (private mode / quota exceeded)
  }
}

export type ModelRatioVisualEditorProps = {
  savedModelPrice: string
  savedModelRatio: string
  savedCacheRatio: string
  savedCreateCacheRatio: string
  savedCompletionRatio: string
  savedImageRatio: string
  savedAudioRatio: string
  savedAudioCompletionRatio: string
  savedBillingMode: string
  savedBillingExpr: string
  savedPluginBillingExpr?: string
  modelPrice: string
  modelRatio: string
  cacheRatio: string
  createCacheRatio: string
  completionRatio: string
  imageRatio: string
  audioRatio: string
  audioCompletionRatio: string
  billingMode: string
  billingExpr: string
  pluginBillingExpr?: string
  candidateModelNames?: string[]
  candidateModelsLoading?: boolean
  filterMode?: 'all' | 'unset'
  onChange: (field: string, value: string) => void
  onSave: () => void | Promise<void>
  isSaving: boolean
  /** Whether the open editor holds edits not yet committed to the draft. */
  onEditorDirtyChange?: (dirty: boolean) => void
}

export function buildEditableModelData(model: ModelRow): ModelRatioData {
  const editableModel = model.draft ?? model.saved ?? model
  let editBillingMode: PricingMode = 'per-token'
  if (editableModel.billingMode === 'tiered_expr') {
    editBillingMode = 'tiered_expr'
  } else if (editableModel.price && editableModel.price !== '') {
    editBillingMode = 'per-request'
  }
  return {
    name: editableModel.name,
    price: editableModel.price,
    ratio: editableModel.ratio,
    cacheRatio: editableModel.cacheRatio,
    createCacheRatio: editableModel.createCacheRatio,
    completionRatio: editableModel.completionRatio,
    imageRatio: editableModel.imageRatio,
    audioRatio: editableModel.audioRatio,
    audioCompletionRatio: editableModel.audioCompletionRatio,
    billingMode: editBillingMode,
    billingExpr: editableModel.billingExpr,
    pluginBillingExpr: editableModel.pluginBillingExpr,
    requestRuleExpr: editableModel.requestRuleExpr,
  }
}

export function buildModelRows(
  savedOptions: PricingOptions,
  draftOptions: PricingOptions,
  filterMode: 'all' | 'unset',
  candidateModelNames: string[] | undefined,
  issueModelNames: Iterable<string>
): ModelRow[] {
  const savedByName = new Map(
    pricingRows(savedOptions).map((row) => [row.name, row])
  )
  const draftByName = new Map(
    pricingRows(draftOptions).map((row) => [row.name, row])
  )
  // A plugin model that was never priced has no saved row; list it so its
  // pricing issue can be seen and fixed here.
  const modelNames =
    filterMode === 'unset'
      ? new Set(candidateModelNames ?? [])
      : new Set([
          ...savedByName.keys(),
          ...draftByName.keys(),
          ...issueModelNames,
        ])

  return (
    [...modelNames]
      .map((name) =>
        buildModelRow(name, savedByName.get(name), draftByName.get(name))
      )
      // A pending deletion stays listed with its undo action until saved.
      .filter(
        (row) =>
          filterMode !== 'unset' ||
          (!row.isDraftDeleted && isBasePricingUnset(row.saved))
      )
      .sort((a, b) => a.name.localeCompare(b.name))
  )
}

export function countModelModes(
  models: ModelRow[],
  taskModelNames: Set<string>
) {
  const counts = {
    'per-token': 0,
    'per-request': 0,
    tiered_expr: 0,
    [TASK_PRICING_MODE_FILTER]: 0,
  }
  for (const model of models) {
    const mode =
      model.billingMode === 'per-request' || model.billingMode === 'tiered_expr'
        ? model.billingMode
        : 'per-token'
    counts[mode] += 1
    if (
      taskModelNames.has(model.name) &&
      model.billingMode === 'tiered_expr' &&
      Boolean(model.billingExpr)
    ) {
      counts[TASK_PRICING_MODE_FILTER] += 1
    }
  }
  return counts
}

export function deleteModelFromPricingOptions(
  name: string,
  draft: {
    modelPrice: string
    modelRatio: string
    cacheRatio: string
    createCacheRatio: string
    completionRatio: string
    imageRatio: string
    audioRatio: string
    audioCompletionRatio: string
    billingMode: string
    billingExpr: string
    pluginBillingExpr: string
  },
  onChange: (field: string, value: string) => void
): void {
  const fields: Array<[string, string]> = [
    ['ModelPrice', draft.modelPrice],
    ['ModelRatio', draft.modelRatio],
    ['CacheRatio', draft.cacheRatio],
    ['CreateCacheRatio', draft.createCacheRatio],
    ['CompletionRatio', draft.completionRatio],
    ['ImageRatio', draft.imageRatio],
    ['AudioRatio', draft.audioRatio],
    ['AudioCompletionRatio', draft.audioCompletionRatio],
    ['billing_setting.billing_mode', draft.billingMode],
    ['billing_setting.billing_expr', draft.billingExpr],
  ]

  const pluginExprMap = parseJsonRecord<string>(draft.pluginBillingExpr)
  for (const variant of Object.keys(pluginExprMap)) {
    if (splitPluginBillingExprKey(variant)?.[1] === name) {
      delete pluginExprMap[variant]
    }
  }
  onChange('billing_setting.plugin_billing_expr', JSON.stringify(pluginExprMap))

  for (const [key, raw] of fields) {
    const map = parseJsonRecord(raw)
    delete map[name]
    onChange(key, JSON.stringify(map, null, 2))
  }
}

export function restoreModelInPricingOptions(
  name: string,
  draftOptions: PricingOptions,
  savedOptions: PricingOptions,
  onChange: (field: string, value: string) => void
): void {
  for (const key of PRICING_KEYS) {
    const draft = parseJsonRecord(draftOptions[key])
    const saved = parseJsonRecord(savedOptions[key])
    for (const entry of new Set([
      ...Object.keys(draft),
      ...Object.keys(saved),
    ])) {
      const model =
        key === 'billing_setting.plugin_billing_expr'
          ? splitPluginBillingExprKey(entry)?.[1]
          : entry
      if (model !== name) continue
      if (Object.hasOwn(saved, entry)) draft[entry] = saved[entry]
      else delete draft[entry]
    }
    onChange(key, JSON.stringify(draft, null, 2))
  }
}

export function modelRatioEditorPropsEqual(
  prevProps: ModelRatioVisualEditorProps,
  nextProps: ModelRatioVisualEditorProps
): boolean {
  return (
    prevProps.savedModelPrice === nextProps.savedModelPrice &&
    prevProps.savedModelRatio === nextProps.savedModelRatio &&
    prevProps.savedCacheRatio === nextProps.savedCacheRatio &&
    prevProps.savedCreateCacheRatio === nextProps.savedCreateCacheRatio &&
    prevProps.savedCompletionRatio === nextProps.savedCompletionRatio &&
    prevProps.savedImageRatio === nextProps.savedImageRatio &&
    prevProps.savedAudioRatio === nextProps.savedAudioRatio &&
    prevProps.savedAudioCompletionRatio ===
      nextProps.savedAudioCompletionRatio &&
    prevProps.savedBillingMode === nextProps.savedBillingMode &&
    prevProps.savedBillingExpr === nextProps.savedBillingExpr &&
    prevProps.savedPluginBillingExpr === nextProps.savedPluginBillingExpr &&
    prevProps.modelPrice === nextProps.modelPrice &&
    prevProps.modelRatio === nextProps.modelRatio &&
    prevProps.cacheRatio === nextProps.cacheRatio &&
    prevProps.createCacheRatio === nextProps.createCacheRatio &&
    prevProps.completionRatio === nextProps.completionRatio &&
    prevProps.imageRatio === nextProps.imageRatio &&
    prevProps.audioRatio === nextProps.audioRatio &&
    prevProps.audioCompletionRatio === nextProps.audioCompletionRatio &&
    prevProps.billingMode === nextProps.billingMode &&
    prevProps.billingExpr === nextProps.billingExpr &&
    prevProps.pluginBillingExpr === nextProps.pluginBillingExpr &&
    prevProps.candidateModelNames === nextProps.candidateModelNames &&
    prevProps.candidateModelsLoading === nextProps.candidateModelsLoading &&
    prevProps.filterMode === nextProps.filterMode &&
    prevProps.onChange === nextProps.onChange &&
    prevProps.onSave === nextProps.onSave &&
    prevProps.isSaving === nextProps.isSaving &&
    prevProps.onEditorDirtyChange === nextProps.onEditorDirtyChange
  )
}
