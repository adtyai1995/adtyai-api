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
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  buildPruneObjectsValueText,
  buildReturnErrorValueText,
  createDefaultCondition,
  parsePruneObjectsDraft,
  parseReturnErrorDraft,
  verifyJSON,
} from './param-override-draft-utils'
import type {
  ParamOverrideCondition,
  ParamOverrideEditorDialogProps,
  ParamOverrideOperation,
  PruneObjectsDraft,
  PruneRule,
  ReturnErrorDraft,
} from './param-override-presets'
import {
  applyTemplatePresetState,
  buildOperationsJson,
  buildVisualJsonValue,
  parseInitialState,
  parseVisualModeFromJson,
} from './param-override-serialization'
import {
  cloneOperation,
  createDefaultOperation,
  filterOperations,
  getTopOperationModes,
  isOperationBlank,
  reorderOperations,
} from './param-override-utils'

const getErrorMessage = (error: unknown, fallback = ''): string => {
  if (error instanceof Error && error.message) return error.message
  return fallback
}

export function useParamOverrideEditorState(
  options: ParamOverrideEditorDialogProps
) {
  const { open, value, onOpenChange, onSave } = options
  const { t } = useTranslation()

  const [editMode, setEditMode] = useState<'visual' | 'json'>('visual')
  const [visualMode, setVisualMode] = useState<'operations' | 'legacy'>(
    'operations'
  )
  const [legacyValue, setLegacyValue] = useState('')
  const [operations, setOperations] = useState<ParamOverrideOperation[]>([
    createDefaultOperation(),
  ])
  const [jsonText, setJsonText] = useState('')
  const [jsonError, setJsonError] = useState('')
  const [operationSearch, setOperationSearch] = useState('')
  const [selectedOperationId, setSelectedOperationId] = useState('')
  const [expandedConditions, setExpandedConditions] = useState<
    Record<string, boolean>
  >({})
  const [templatePresetKey, setTemplatePresetKey] =
    useState('operations_default')

  // Initialize state when dialog opens
  useEffect(() => {
    if (!open) return
    const state = parseInitialState(value)
    setEditMode(state.editMode)
    setVisualMode(state.visualMode)
    setLegacyValue(state.legacyValue)
    setOperations(state.operations)
    setJsonText(state.jsonText)
    setJsonError(state.jsonError)
    setOperationSearch('')
    setSelectedOperationId(state.operations[0]?.id || '')
    setExpandedConditions({})
    setTemplatePresetKey(
      state.visualMode === 'legacy' ? 'legacy_default' : 'operations_default'
    )
  }, [open, value])

  // Keep selectedOperationId valid
  useEffect(() => {
    if (operations.length === 0) {
      setSelectedOperationId('')
      return
    }
    if (!operations.some((o) => o.id === selectedOperationId)) {
      setSelectedOperationId(operations[0].id)
    }
  }, [operations, selectedOperationId])

  const operationCount = useMemo(
    () => operations.filter((o) => !isOperationBlank(o)).length,
    [operations]
  )

  const filteredOperations = useMemo(
    () => filterOperations(operations, operationSearch),
    [operationSearch, operations]
  )

  const selectedOperation = useMemo(
    () => operations.find((o) => o.id === selectedOperationId),
    [operations, selectedOperationId]
  )

  const selectedOperationIndex = useMemo(
    () => operations.findIndex((o) => o.id === selectedOperationId),
    [operations, selectedOperationId]
  )

  const returnErrorDraft = useMemo(() => {
    if (!selectedOperation || selectedOperation.mode !== 'return_error') {
      return null
    }
    return parseReturnErrorDraft(selectedOperation.value_text)
  }, [selectedOperation])

  const pruneObjectsDraft = selectedOperation?.prune_draft ?? null

  const topOperationModes = useMemo(
    () => getTopOperationModes(operations),
    [operations]
  )

  // ---------------------------------------------------------------------------
  // Operations
  // ---------------------------------------------------------------------------

  const updateOperation = useCallback(
    (operationId: string, patch: Partial<ParamOverrideOperation>) => {
      setOperations((prev) =>
        prev.map((op) => {
          if (op.id !== operationId) return op
          const next = { ...op, ...patch }
          if (next.mode !== op.mode || patch.value_text !== undefined) {
            next.prune_draft =
              next.mode === 'prune_objects'
                ? parsePruneObjectsDraft(next.value_text)
                : null
          }
          return next
        })
      )
    },
    []
  )

  const addOperation = useCallback(() => {
    const created = createDefaultOperation()
    setOperations((prev) => [...prev, created])
    setSelectedOperationId(created.id)
  }, [])

  const duplicateOperation = useCallback(
    (operationId: string) => {
      const source = operations.find((o) => o.id === operationId)
      if (!source) return
      const cloned = cloneOperation(source)
      setOperations((prev) => {
        const idx = prev.findIndex((o) => o.id === operationId)
        if (idx < 0) return prev
        const next = [...prev]
        next.splice(idx + 1, 0, cloned)
        return next
      })
      setSelectedOperationId(cloned.id)
    },
    [operations]
  )

  const removeOperation = useCallback((operationId: string) => {
    setOperations((prev) => {
      if (prev.length <= 1) return [createDefaultOperation()]
      return prev.filter((o) => o.id !== operationId)
    })
  }, [])

  const reorderOperationList = useCallback(
    (sourceId: string, targetId: string, position: 'before' | 'after') => {
      setOperations((prev) =>
        reorderOperations(prev, sourceId, targetId, position)
      )
      setSelectedOperationId(sourceId)
    },
    []
  )

  // ---------------------------------------------------------------------------
  // Conditions
  // ---------------------------------------------------------------------------

  const addCondition = useCallback((operationId: string) => {
    const created = createDefaultCondition()
    setOperations((prev) =>
      prev.map((op) =>
        op.id === operationId
          ? { ...op, conditions: [...op.conditions, created] }
          : op
      )
    )
    setExpandedConditions((prev) => ({ ...prev, [created.id]: true }))
  }, [])

  const updateCondition = useCallback(
    (
      operationId: string,
      conditionId: string,
      patch: Partial<ParamOverrideCondition>
    ) => {
      setOperations((prev) =>
        prev.map((op) =>
          op.id === operationId
            ? {
                ...op,
                conditions: op.conditions.map((c) =>
                  c.id === conditionId ? { ...c, ...patch } : c
                ),
              }
            : op
        )
      )
    },
    []
  )

  const removeCondition = useCallback(
    (operationId: string, conditionId: string) => {
      setOperations((prev) =>
        prev.map((op) =>
          op.id === operationId
            ? {
                ...op,
                conditions: op.conditions.filter((c) => c.id !== conditionId),
              }
            : op
        )
      )
    },
    []
  )

  const setConditionExpanded = useCallback(
    (conditionId: string, expanded: boolean) => {
      setExpandedConditions((prev) => ({ ...prev, [conditionId]: expanded }))
    },
    []
  )

  const expandAllConditions = useCallback(() => {
    if (!selectedOperation) return
    const map: Record<string, boolean> = {}
    for (const c of selectedOperation.conditions) map[c.id] = true
    setExpandedConditions((prev) => ({ ...prev, ...map }))
  }, [selectedOperation])

  const collapseAllConditions = useCallback(() => {
    if (!selectedOperation) return
    const map: Record<string, boolean> = {}
    for (const c of selectedOperation.conditions) map[c.id] = false
    setExpandedConditions((prev) => ({ ...prev, ...map }))
  }, [selectedOperation])

  // ---------------------------------------------------------------------------
  // Mode-Specific Draft Updaters
  // ---------------------------------------------------------------------------

  const updateReturnErrorDraft = useCallback(
    (operationId: string, draftPatch: Partial<ReturnErrorDraft>) => {
      setOperations((prev) =>
        prev.map((op) => {
          if (op.id !== operationId) return op
          const draft = parseReturnErrorDraft(op.value_text)
          const nextDraft = { ...draft, ...draftPatch }
          return {
            ...op,
            value_text: buildReturnErrorValueText(nextDraft),
          }
        })
      )
    },
    []
  )

  const updatePruneObjectsDraft = useCallback(
    (
      operationId: string,
      updater:
        | Partial<PruneObjectsDraft>
        | ((draft: PruneObjectsDraft) => PruneObjectsDraft)
    ) => {
      setOperations((prev) =>
        prev.map((op) => {
          if (op.id !== operationId) return op
          const draft = op.prune_draft
          if (!draft) return op
          const nextDraft =
            typeof updater === 'function'
              ? updater(draft)
              : { ...draft, ...updater }
          return {
            ...op,
            // Keep unfinished rows and their IDs in local state. The serialized
            // value is only the valid payload, never the source of the next edit.
            prune_draft: nextDraft,
            value_text: buildPruneObjectsValueText(nextDraft),
          }
        })
      )
    },
    []
  )

  const addPruneRule = useCallback(
    (operationId: string) => {
      updatePruneObjectsDraft(operationId, (draft) => ({
        ...draft,
        simpleMode: false,
        rules: [...draft.rules, createDefaultCondition()],
      }))
    },
    [updatePruneObjectsDraft]
  )

  const updatePruneRule = useCallback(
    (operationId: string, ruleId: string, patch: Partial<PruneRule>) => {
      updatePruneObjectsDraft(operationId, (draft) => ({
        ...draft,
        rules: draft.rules.map((r) =>
          r.id === ruleId ? { ...r, ...patch } : r
        ),
      }))
    },
    [updatePruneObjectsDraft]
  )

  const removePruneRule = useCallback(
    (operationId: string, ruleId: string) => {
      updatePruneObjectsDraft(operationId, (draft) => ({
        ...draft,
        rules: draft.rules.filter((r) => r.id !== ruleId),
      }))
    },
    [updatePruneObjectsDraft]
  )

  // ---------------------------------------------------------------------------
  // Mode Switching, Templates, Validation & Save
  // ---------------------------------------------------------------------------

  const buildVisualJson = useCallback(
    (): string => buildVisualJsonValue(visualMode, legacyValue, operations, t),
    [legacyValue, operations, t, visualMode]
  )

  const switchToJsonMode = useCallback(() => {
    if (editMode === 'json') return
    try {
      setJsonText(buildVisualJson())
      setJsonError('')
    } catch (error) {
      const message = getErrorMessage(error)
      toast.error(message)
      if (visualMode === 'legacy') {
        setJsonText(legacyValue)
      } else {
        setJsonText(buildOperationsJson(operations, { validate: false }, t))
      }
      setJsonError(message || t('Parameter configuration error'))
    }
    setEditMode('json')
  }, [buildVisualJson, editMode, legacyValue, operations, t, visualMode])

  const switchToVisualMode = useCallback(() => {
    if (editMode === 'visual') return
    const result = parseVisualModeFromJson(jsonText, t)
    if (!result.ok) {
      toast.error(result.error)
      return
    }
    setVisualMode(result.visualMode)
    setOperations(result.operations)
    setSelectedOperationId(result.selectedOperationId)
    setLegacyValue(result.legacyValue)
    setJsonError('')
    setEditMode('visual')
    if (result.templatePresetKey) {
      setTemplatePresetKey(result.templatePresetKey)
    }
  }, [editMode, jsonText, t])

  const fillTemplate = useCallback(
    (mode: 'fill' | 'append') => {
      const result = applyTemplatePresetState({
        mode,
        templatePresetKey,
        visualMode,
        legacyValue,
        operations,
        t,
      })
      if (!result.ok) {
        toast.error(result.error)
        return
      }
      setVisualMode(result.visualMode)
      setOperations(result.operations)
      if (result.selectedOperationId !== undefined) {
        setSelectedOperationId(result.selectedOperationId)
      }
      if (result.legacyValue !== undefined) {
        setLegacyValue(result.legacyValue)
      }
      setJsonText(result.jsonText)
      setJsonError('')
      setEditMode('visual')
    },
    [legacyValue, operations, t, templatePresetKey, visualMode]
  )

  const resetEditorState = useCallback(() => {
    const fallback = createDefaultOperation()
    setVisualMode('operations')
    setLegacyValue('')
    setOperations([fallback])
    setSelectedOperationId(fallback.id)
    setJsonText('')
    setJsonError('')
    setTemplatePresetKey('operations_default')
    setEditMode('visual')
  }, [])

  const handleJsonChange = useCallback(
    (nextValue: string) => {
      setJsonText(nextValue)
      const trimmed = nextValue.trim()
      if (!trimmed) {
        setJsonError('')
        return
      }
      setJsonError(verifyJSON(trimmed) ? '' : t('JSON format error'))
    },
    [t]
  )

  const visualValidationError = useMemo(() => {
    if (editMode !== 'visual') return ''
    try {
      buildVisualJson()
      return ''
    } catch (error) {
      return getErrorMessage(error, t('Parameter configuration error'))
    }
  }, [buildVisualJson, editMode, t])

  const handleSave = useCallback(() => {
    try {
      let result = ''
      if (editMode === 'json') {
        const trimmed = jsonText.trim()
        if (trimmed) {
          if (!verifyJSON(trimmed)) {
            throw new Error(t('Parameter override must be valid JSON format'))
          }
          result = JSON.stringify(JSON.parse(trimmed), null, 2)
        }
      } else {
        result = buildVisualJson()
      }
      onSave(result)
      onOpenChange(false)
    } catch (error) {
      toast.error(getErrorMessage(error))
    }
  }, [buildVisualJson, editMode, jsonText, onOpenChange, onSave, t])

  return {
    editMode,
    visualMode,
    legacyValue,
    setLegacyValue,
    operations,
    operationCount,
    filteredOperations,
    operationSearch,
    setOperationSearch,
    selectedOperationId,
    setSelectedOperationId,
    selectedOperation,
    selectedOperationIndex,
    returnErrorDraft,
    pruneObjectsDraft,
    topOperationModes,
    expandedConditions,
    setConditionExpanded,
    templatePresetKey,
    setTemplatePresetKey,
    jsonText,
    jsonError,
    visualValidationError,
    updateOperation,
    addOperation,
    duplicateOperation,
    removeOperation,
    reorderOperationList,
    addCondition,
    updateCondition,
    removeCondition,
    expandAllConditions,
    collapseAllConditions,
    updateReturnErrorDraft,
    updatePruneObjectsDraft,
    addPruneRule,
    updatePruneRule,
    removePruneRule,
    switchToJsonMode,
    switchToVisualMode,
    fillTemplate,
    resetEditorState,
    handleJsonChange,
    handleSave,
  }
}
