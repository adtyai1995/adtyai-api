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
import {
  isRecord,
  parseLooseValue,
  verifyJSON,
} from './param-override-draft-utils'
import {
  type EditorState,
  MODE_META,
  type ParamOverrideOperation,
  TEMPLATE_PRESET_CONFIG,
  type TranslateFn,
} from './param-override-presets'
import {
  buildConditionPayload,
  createDefaultOperation,
  extractTemplateOperations,
  isOperationBlank,
  normalizeOperation,
  validateOperations,
} from './param-override-utils'

export type VisualTransitionResult =
  | {
      ok: true
      visualMode: 'operations' | 'legacy'
      operations: ParamOverrideOperation[]
      selectedOperationId: string
      legacyValue: string
      templatePresetKey?: string
    }
  | { ok: false; error: string }

export type TemplateApplyResult =
  | {
      ok: true
      visualMode: 'operations' | 'legacy'
      operations: ParamOverrideOperation[]
      selectedOperationId?: string
      legacyValue?: string
      jsonText: string
    }
  | { ok: false; error: string }

export const parseInitialState = (rawValue: string): EditorState => {
  const text = typeof rawValue === 'string' ? rawValue : ''
  const trimmed = text.trim()
  if (!trimmed) {
    return {
      editMode: 'visual',
      visualMode: 'operations',
      legacyValue: '',
      operations: [createDefaultOperation()],
      jsonText: '',
      jsonError: '',
    }
  }

  if (!verifyJSON(trimmed)) {
    return {
      editMode: 'json',
      visualMode: 'operations',
      legacyValue: '',
      operations: [createDefaultOperation()],
      jsonText: text,
      jsonError: 'Invalid JSON format',
    }
  }

  const parsed: unknown = JSON.parse(trimmed)
  const pretty = JSON.stringify(parsed, null, 2)

  if (isRecord(parsed) && Array.isArray(parsed.operations)) {
    const rawOperations = parsed.operations.map((item) =>
      normalizeOperation(isRecord(item) ? item : {})
    )
    return {
      editMode: 'visual',
      visualMode: 'operations',
      legacyValue: '',
      operations:
        rawOperations.length > 0 ? rawOperations : [createDefaultOperation()],
      jsonText: pretty,
      jsonError: '',
    }
  }

  if (isRecord(parsed)) {
    return {
      editMode: 'visual',
      visualMode: 'legacy',
      legacyValue: pretty,
      operations: [createDefaultOperation()],
      jsonText: pretty,
      jsonError: '',
    }
  }

  return {
    editMode: 'json',
    visualMode: 'operations',
    legacyValue: '',
    operations: [createDefaultOperation()],
    jsonText: pretty,
    jsonError: '',
  }
}

export const buildOperationsJson = (
  sourceOperations: ParamOverrideOperation[],
  options: { validate: boolean },
  t: TranslateFn
): string => {
  const filteredOps = sourceOperations.filter((o) => !isOperationBlank(o))
  if (filteredOps.length === 0) return ''

  if (options.validate) {
    const message = validateOperations(filteredOps, t)
    if (message) throw new Error(message)
  }

  const payloadOps = filteredOps.map((operation) => {
    const mode = operation.mode || 'set'
    const meta = MODE_META[mode] || MODE_META.set
    const descriptionValue = String(operation.description || '').trim()
    const pathValue = operation.path.trim()
    const fromValue = operation.from.trim()
    const toValue = operation.to.trim()
    const payload: Record<string, unknown> = { mode }
    if (descriptionValue) payload.description = descriptionValue
    if (meta.path) payload.path = pathValue
    if (meta.pathOptional && pathValue) payload.path = pathValue
    if (meta.value) payload.value = parseLooseValue(operation.value_text)
    if (meta.keepOrigin && operation.keep_origin) payload.keep_origin = true
    if (meta.from) payload.from = fromValue
    if (!meta.to && operation.to.trim()) payload.to = toValue
    if (meta.to) payload.to = toValue
    if (meta.pathAlias) {
      if (!payload.from && pathValue) payload.from = pathValue
      if (!payload.to && pathValue) payload.to = pathValue
    }
    const conditions = operation.conditions
      .map(buildConditionPayload)
      .filter((item): item is Record<string, unknown> => item !== null)
    if (conditions.length > 0) {
      payload.conditions = conditions
      payload.logic = operation.logic === 'AND' ? 'AND' : 'OR'
    }
    return payload
  })

  return JSON.stringify({ operations: payloadOps }, null, 2)
}

export const buildVisualJsonValue = (
  visualMode: 'operations' | 'legacy',
  legacyValue: string,
  operations: ParamOverrideOperation[],
  t: TranslateFn
): string => {
  if (visualMode === 'legacy') {
    const trimmed = legacyValue.trim()
    if (!trimmed) return ''
    if (!verifyJSON(trimmed)) {
      throw new Error(t('Parameter override must be valid JSON format'))
    }
    const parsed: unknown = JSON.parse(trimmed)
    if (!isRecord(parsed)) {
      throw new Error(t('Legacy format must be a JSON object'))
    }
    return JSON.stringify(parsed, null, 2)
  }
  return buildOperationsJson(operations, { validate: true }, t)
}

export const parseVisualModeFromJson = (
  jsonText: string,
  t: TranslateFn
): VisualTransitionResult => {
  const trimmed = jsonText.trim()
  if (!trimmed) {
    const fallback = createDefaultOperation()
    return {
      ok: true,
      visualMode: 'operations',
      operations: [fallback],
      selectedOperationId: fallback.id,
      legacyValue: '',
    }
  }
  if (!verifyJSON(trimmed)) {
    return {
      ok: false,
      error: t('Parameter override must be valid JSON format'),
    }
  }
  const parsed: unknown = JSON.parse(trimmed)
  if (isRecord(parsed) && Array.isArray(parsed.operations)) {
    const rawOps = parsed.operations.map((item) =>
      normalizeOperation(isRecord(item) ? item : {})
    )
    const nextOps = rawOps.length > 0 ? rawOps : [createDefaultOperation()]
    return {
      ok: true,
      visualMode: 'operations',
      operations: nextOps,
      selectedOperationId: nextOps[0]?.id || '',
      legacyValue: '',
      templatePresetKey: 'operations_default',
    }
  }
  if (isRecord(parsed)) {
    const fallback = createDefaultOperation()
    return {
      ok: true,
      visualMode: 'legacy',
      operations: [fallback],
      selectedOperationId: fallback.id,
      legacyValue: JSON.stringify(parsed, null, 2),
      templatePresetKey: 'legacy_default',
    }
  }
  return {
    ok: false,
    error: t('Parameter override must be a valid JSON object'),
  }
}

export const applyTemplatePresetState = (params: {
  mode: 'fill' | 'append'
  templatePresetKey: string
  visualMode: 'operations' | 'legacy'
  legacyValue: string
  operations: ParamOverrideOperation[]
  t: TranslateFn
}): TemplateApplyResult => {
  const preset =
    TEMPLATE_PRESET_CONFIG[params.templatePresetKey] ||
    TEMPLATE_PRESET_CONFIG.operations_default
  const payload = preset.payload

  if (preset.kind === 'legacy') {
    let nextPayload = payload
    if (params.mode === 'append' && params.visualMode === 'legacy') {
      const trimmed = params.legacyValue.trim()
      let parsedCurrent: Record<string, unknown> = {}
      if (trimmed) {
        if (!verifyJSON(trimmed)) {
          return {
            ok: false,
            error: params.t('Current legacy JSON is invalid, cannot append'),
          }
        }
        const parsedValue: unknown = JSON.parse(trimmed)
        if (isRecord(parsedValue)) {
          parsedCurrent = parsedValue
        }
      }
      nextPayload = { ...payload, ...parsedCurrent }
    }
    const text = JSON.stringify(nextPayload, null, 2)
    return {
      ok: true,
      visualMode: 'legacy',
      legacyValue: text,
      operations: [createDefaultOperation()],
      jsonText: text,
    }
  }

  const operationsPayload = extractTemplateOperations(payload)
  if (params.mode === 'append') {
    const appended = operationsPayload.map(normalizeOperation)
    const existing =
      params.visualMode === 'operations'
        ? params.operations.filter((o) => !isOperationBlank(o))
        : []
    const nextOps = [...existing, ...appended]
    return {
      ok: true,
      visualMode: 'operations',
      operations: nextOps.length > 0 ? nextOps : appended,
      selectedOperationId: nextOps[0]?.id || appended[0]?.id || '',
      legacyValue: '',
      jsonText: '',
    }
  }

  const nextOps = operationsPayload.map(normalizeOperation)
  const finalOps = nextOps.length > 0 ? nextOps : [createDefaultOperation()]
  return {
    ok: true,
    visualMode: 'operations',
    operations: finalOps,
    selectedOperationId: finalOps[0]?.id || '',
    jsonText: JSON.stringify({ operations: operationsPayload }, null, 2),
  }
}
