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
  type RefObject,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import type { UseFormReturn } from 'react-hook-form'

import {
  REDIRECT_PANEL_MIN_VIEWPORT,
  useRedirectPanelPlacement,
} from '../../hooks/use-redirect-panel-placement'
import {
  extractMappingSourceModels,
  extractRedirectModels,
  formatModelsArray,
  mergeModelMappingPairs,
  type ChannelFormValues,
  type ModelMappingPair,
} from '../../lib'
import type { ChannelConfigurationSection } from '../../lib/channel-configuration'
import type {
  ModelMappingBatchResult,
  ModelMappingBatchSource,
} from '../model-mapping-batch-dialog'
import type { ModelMappingDraftRequest } from '../model-mapping-editor'
import {
  analyzeModelMappingGuardrail,
  computeSyncedModelsForMapping,
  getModelMappingSyncBaseline,
} from './channel-mutate-helpers'

type UseChannelModelMappingParams = {
  form: UseFormReturn<ChannelFormValues>
  channelFormRef: RefObject<HTMLFormElement | null>
  drawerSide: 'left' | 'right'
  currentModelsArray: string[]
  currentModelMapping: string | undefined
  setConfigurationSection: (section: ChannelConfigurationSection) => void
}

export function useChannelModelMapping(params: UseChannelModelMappingParams) {
  const {
    form,
    channelFormRef,
    drawerSide,
    currentModelsArray,
    currentModelMapping,
    setConfigurationSection,
  } = params

  const [mappingDraftRequest, setMappingDraftRequest] =
    useState<ModelMappingDraftRequest | null>(null)
  const mappingDraftTokenRef = useRef(0)
  const [batchMapping, setBatchMapping] = useState<{
    source: ModelMappingBatchSource
  } | null>(null)
  const [redirectPanelOpen, setRedirectPanelOpen] = useState(false)
  const [redirectSyncModels, setRedirectSyncModels] = useState(true)
  const syncedAliasesRef = useRef(new Set<string>())
  const syncedTargetsRef = useRef(new Set<string>())

  // The drawer stays mounted between channels, so the sync baseline must be
  // rebuilt whenever another channel is loaded.
  const resetModelMappingSync = useCallback(
    (mapping = '', modelsValue = '') => {
      const baseline = getModelMappingSyncBaseline(mapping, modelsValue)
      syncedAliasesRef.current = baseline.aliases
      syncedTargetsRef.current = baseline.targets
    },
    []
  )

  const [viewportWide, setViewportWide] = useState(
    () => window.innerWidth >= REDIRECT_PANEL_MIN_VIEWPORT
  )
  useEffect(() => {
    const update = () =>
      setViewportWide(window.innerWidth >= REDIRECT_PANEL_MIN_VIEWPORT)
    update()
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [])

  const redirectPanelPlacement = useRedirectPanelPlacement(
    channelFormRef,
    redirectPanelOpen && viewportWide,
    drawerSide
  )
  const redirectPanelActive =
    redirectPanelOpen && viewportWide && redirectPanelPlacement !== null

  const redirectModelList = useMemo(
    () => extractRedirectModels(currentModelMapping || ''),
    [currentModelMapping]
  )

  const redirectModelKeyList = useMemo(
    () => extractMappingSourceModels(currentModelMapping || ''),
    [currentModelMapping]
  )

  const modelMappingGuardrail = useMemo(
    () => analyzeModelMappingGuardrail(currentModelMapping, currentModelsArray),
    [currentModelMapping, currentModelsArray]
  )

  const mappingCount = modelMappingGuardrail.entries.length

  const upstreamAliases = useMemo(() => {
    const aliases: Record<string, string> = {}
    for (const entry of modelMappingGuardrail.entries) {
      aliases[entry.target] ??= entry.source
    }
    return aliases
  }, [modelMappingGuardrail.entries])

  const raiseMappingDraft = useCallback(
    (from: string, to: string, focus?: 'from' | 'to') => {
      mappingDraftTokenRef.current += 1
      setMappingDraftRequest({
        from,
        to,
        focus,
        token: mappingDraftTokenRef.current,
      })
    },
    []
  )

  const clearMappingDraftRequest = useCallback(() => {
    setMappingDraftRequest(null)
  }, [])

  // Open a mapping row for a model the user picked elsewhere and hand focus to
  // the editor on the routing tab. Drafts are saved once both names are set.
  const requestMappingDraft = useCallback(
    (from: string, to: string) => {
      setConfigurationSection('routing')
      raiseMappingDraft(from, to)
    },
    [setConfigurationSection, raiseMappingDraft]
  )

  // Keep the model list in step with mappings edited from the redirect panel:
  // complete pairs publish the request name and hide the raw upstream name,
  // deleting a pair reverses that. The refs remember what this sync changed so
  // only its own additions and removals are undone.
  const syncModelsWithMapping = useCallback(
    (mapping: string) => {
      const synced = computeSyncedModelsForMapping(
        mapping,
        form.getValues('models') || '',
        syncedAliasesRef.current,
        syncedTargetsRef.current
      )
      if (!synced) return
      syncedAliasesRef.current = synced.aliases
      syncedTargetsRef.current = synced.targets
      form.setValue('models', formatModelsArray(synced.models))
    },
    [form]
  )

  const applyMappingPairs = useCallback(
    (pairs: ModelMappingPair[], sync: boolean) => {
      const current = form.getValues('model_mapping') || ''
      const merged = mergeModelMappingPairs(current, pairs)
      if (merged === null) return
      form.setValue('model_mapping', merged, { shouldDirty: true })
      if (sync) {
        // Mapping edits made outside the redirect panel are not synced, so
        // rebase on the current values and revert only this batch's changes.
        resetModelMappingSync(current, form.getValues('models') || '')
        syncModelsWithMapping(merged)
      }
    },
    [form, resetModelMappingSync, syncModelsWithMapping]
  )

  const handleBatchMappingApply = useCallback(
    (result: ModelMappingBatchResult) =>
      applyMappingPairs(result.pairs, result.syncModels),
    [applyMappingPairs]
  )

  const handlePanelMappingChange = useCallback(
    (value: string) => {
      form.setValue('model_mapping', value, { shouldDirty: true })
    },
    [form]
  )

  const handlePanelMappingCommit = useCallback(
    (value: string) => {
      if (redirectSyncModels) syncModelsWithMapping(value)
    },
    [redirectSyncModels, syncModelsWithMapping]
  )

  const openRedirectPanel = useCallback(() => {
    // Pre-existing mappings count as already synced, so opening the panel
    // never rewrites the model list on its own.
    resetModelMappingSync(
      form.getValues('model_mapping') || '',
      form.getValues('models') || ''
    )
    setRedirectPanelOpen(true)
  }, [form, resetModelMappingSync])

  const closeRedirectPanel = useCallback(() => {
    setRedirectPanelOpen(false)
  }, [])

  // Open a draft without guessing or publishing a request name.
  const handleFetchedRedirect = useCallback(
    (model: string) => {
      if (window.innerWidth < REDIRECT_PANEL_MIN_VIEWPORT) {
        requestMappingDraft('', model)
        return
      }
      openRedirectPanel()
      raiseMappingDraft('', model, 'from')
    },
    [requestMappingDraft, openRedirectPanel, raiseMappingDraft]
  )

  return {
    mappingDraftRequest,
    clearMappingDraftRequest,
    batchMapping,
    setBatchMapping,
    redirectPanelOpen,
    redirectSyncModels,
    setRedirectSyncModels,
    viewportWide,
    redirectPanelPlacement,
    redirectPanelActive,
    redirectModelList,
    redirectModelKeyList,
    modelMappingGuardrail,
    mappingCount,
    upstreamAliases,
    resetModelMappingSync,
    requestMappingDraft,
    handleBatchMappingApply,
    handlePanelMappingChange,
    handlePanelMappingCommit,
    openRedirectPanel,
    closeRedirectPanel,
    handleFetchedRedirect,
  }
}

export type ChannelModelMappingState = ReturnType<typeof useChannelModelMapping>
