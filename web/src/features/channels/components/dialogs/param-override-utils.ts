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
  nextLocalId,
  normalizeCondition,
  parseConditionValue,
  parseLooseValue,
  parsePassHeaderNames,
  parsePruneObjectsDraft,
  toValueText,
} from './param-override-draft-utils'
import {
  FROM_REQUIRED_MODES,
  MODE_META,
  OPERATION_MODE_LABEL_MAP,
  OPERATION_MODE_VALUES,
  type ParamOverrideCondition,
  type ParamOverrideOperation,
  TO_REQUIRED_MODES,
  type TranslateFn,
  VALUE_REQUIRED_MODES,
} from './param-override-presets'

// ---------------------------------------------------------------------------
// Operation Normalization & Manipulation
// ---------------------------------------------------------------------------

export const normalizeOperation = (
  operation: Record<string, unknown> = {}
): ParamOverrideOperation => ({
  id: nextLocalId(),
  description:
    typeof operation.description === 'string' ? operation.description : '',
  path: typeof operation.path === 'string' ? operation.path : '',
  mode:
    typeof operation.mode === 'string' &&
    OPERATION_MODE_VALUES.has(operation.mode)
      ? operation.mode
      : 'set',
  value_text: toValueText(operation.value),
  prune_draft:
    operation.mode === 'prune_objects'
      ? parsePruneObjectsDraft(toValueText(operation.value))
      : null,
  keep_origin: operation.keep_origin === true,
  from: typeof operation.from === 'string' ? operation.from : '',
  to: typeof operation.to === 'string' ? operation.to : '',
  logic: String(operation.logic || 'OR').toUpperCase() === 'AND' ? 'AND' : 'OR',
  conditions: Array.isArray(operation.conditions)
    ? operation.conditions.map((item) =>
        normalizeCondition(isRecord(item) ? item : {})
      )
    : [],
})

export const createDefaultOperation = (): ParamOverrideOperation =>
  normalizeOperation({ mode: 'set' })

export const cloneOperation = (
  source: ParamOverrideOperation
): ParamOverrideOperation => {
  const cloned = normalizeOperation({
    description: source.description,
    path: source.path,
    mode: source.mode,
    value: parseLooseValue(source.value_text),
    keep_origin: source.keep_origin,
    from: source.from,
    to: source.to,
    logic: source.logic,
    conditions: source.conditions.map((c) => ({
      path: c.path,
      mode: c.mode,
      value: parseConditionValue(c),
      invert: c.invert,
      pass_missing_key: c.pass_missing_key,
    })),
  })
  if (source.prune_draft) {
    cloned.prune_draft = {
      ...source.prune_draft,
      rules: source.prune_draft.rules.map((rule) => ({
        ...rule,
        id: nextLocalId(),
      })),
    }
  }
  return cloned
}

export const reorderOperations = (
  ops: ParamOverrideOperation[],
  sourceId: string,
  targetId: string,
  position: 'before' | 'after' = 'before'
): ParamOverrideOperation[] => {
  if (!sourceId || !targetId || sourceId === targetId) return ops
  const srcIdx = ops.findIndex((o) => o.id === sourceId)
  if (srcIdx < 0) return ops
  const next = [...ops]
  const [moved] = next.splice(srcIdx, 1)
  if (!moved) return ops
  let insertIdx = next.findIndex((o) => o.id === targetId)
  if (insertIdx < 0) return ops
  if (position === 'after') insertIdx += 1
  next.splice(insertIdx, 0, moved)
  return next
}

export const isOperationBlank = (
  operation: ParamOverrideOperation
): boolean => {
  const hasCondition = operation.conditions.some(
    (c) =>
      c.path.trim() ||
      c.value_text.trim() ||
      c.mode !== 'full' ||
      c.invert ||
      c.pass_missing_key
  )
  return (
    operation.mode === 'set' &&
    !operation.path.trim() &&
    !operation.from.trim() &&
    !operation.to.trim() &&
    operation.value_text.trim() === '' &&
    !operation.keep_origin &&
    !hasCondition
  )
}

export const getOperationSummary = (
  operation: ParamOverrideOperation,
  index: number
): string => {
  const mode = operation.mode || 'set'
  const modeLabel = OPERATION_MODE_LABEL_MAP[mode] || mode
  if (mode === 'sync_fields') {
    const from = operation.from.trim()
    const to = operation.to.trim()
    return `${index + 1}. ${modeLabel} · ${from || to || '-'}`
  }
  const path = operation.path.trim()
  const from = operation.from.trim()
  const to = operation.to.trim()
  return `${index + 1}. ${modeLabel} · ${path || from || to || '-'}`
}

export const filterOperations = (
  operations: ParamOverrideOperation[],
  search: string
): ParamOverrideOperation[] => {
  const keyword = search.trim().toLowerCase()
  if (!keyword) return operations
  return operations.filter((op) => {
    const searchableText = [
      op.description,
      op.mode,
      op.path,
      op.from,
      op.to,
      op.value_text,
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return searchableText.includes(keyword)
  })
}

export const getTopOperationModes = (
  operations: ParamOverrideOperation[]
): [string, number][] => {
  const counts: Record<string, number> = {}
  for (const op of operations) {
    const mode = op.mode || 'set'
    counts[mode] = (counts[mode] || 0) + 1
  }
  return Object.entries(counts)
    .sort((a, b) => b[1] - a[1])
    .slice(0, 4)
}

export const extractTemplateOperations = (
  payload: Record<string, unknown>
): Record<string, unknown>[] => {
  if (!Array.isArray(payload.operations)) return []
  return payload.operations.filter(isRecord)
}

// ---------------------------------------------------------------------------
// Condition Payload & Operations Validation
// ---------------------------------------------------------------------------

export const buildConditionPayload = (
  condition: ParamOverrideCondition
): Record<string, unknown> | null => {
  const path = condition.path.trim()
  if (!path) return null
  const payload: Record<string, unknown> = {
    path,
    mode: condition.mode || 'full',
    value: parseConditionValue(condition),
  }
  if (condition.invert) payload.invert = true
  if (condition.pass_missing_key) payload.pass_missing_key = true
  return payload
}

export const validateOperations = (
  operations: ParamOverrideOperation[],
  t: TranslateFn
): string => {
  for (let i = 0; i < operations.length; i++) {
    const op = operations[i]
    const mode = op.mode || 'set'
    const meta = MODE_META[mode] || MODE_META.set
    const line = i + 1
    const pathValue = op.path.trim()
    const fromValue = op.from.trim()
    const toValue = op.to.trim()

    if (meta.path && !pathValue) {
      return t('Rule {{line}} is missing target path', { line })
    }
    if (FROM_REQUIRED_MODES.has(mode) && !fromValue) {
      if (!(meta.pathAlias && pathValue)) {
        return t('Rule {{line}} is missing source field', { line })
      }
    }
    if (TO_REQUIRED_MODES.has(mode) && !toValue) {
      if (!(meta.pathAlias && pathValue)) {
        return t('Rule {{line}} is missing target field', { line })
      }
    }
    if (VALUE_REQUIRED_MODES.has(mode) && op.value_text.trim() === '') {
      return t('Rule {{line}} is missing value', { line })
    }

    if (mode === 'return_error') {
      const raw = op.value_text.trim()
      if (!raw) return t('Rule {{line}} is missing value', { line })
      try {
        const parsed: unknown = JSON.parse(raw)
        if (isRecord(parsed)) {
          if (!String(parsed.message || '').trim()) {
            return t('Rule {{line}} return_error requires a message field', {
              line,
            })
          }
        }
      } catch {
        /* plain string is allowed */
      }
    }

    if (mode === 'prune_objects') {
      const raw = op.value_text.trim()
      const draft = op.prune_draft
      const hasDraftCondition =
        draft &&
        (draft.typeText.trim() ||
          (!draft.simpleMode && draft.rules.some((rule) => rule.path.trim())))
      const parsed = parseLooseValue(raw)
      // Imported object rules can explicitly match an empty type string.
      const hasExplicitType =
        parsed !== null &&
        typeof parsed === 'object' &&
        Object.hasOwn(parsed, 'type')
      if (!raw || (draft && !hasDraftCondition && !hasExplicitType)) {
        return t('Rule {{line}} prune_objects is missing conditions', { line })
      }
    }

    if (mode === 'pass_headers') {
      const raw = op.value_text.trim()
      if (!raw) {
        return t('Rule {{line}} pass_headers is missing header names', { line })
      }
      const parsed = parseLooseValue(raw)
      const headers = parsePassHeaderNames(parsed)
      if (headers.length === 0) {
        return t('Rule {{line}} pass_headers format is invalid', { line })
      }
    }
  }
  return ''
}
