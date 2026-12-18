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
import { useCallback, useMemo } from 'react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

import type { TaskPluginOption } from '../../api'
import { ERROR_MESSAGES, MODEL_FETCHABLE_TYPES } from '../../constants'
import {
  useChannelModelDiscovery,
  type ChannelModelDiscoveryRequest,
} from '../../hooks/use-channel-model-discovery'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  formatModelsArray,
  type ChannelFormValues,
} from '../../lib'
import type { ChannelConfigurationSection } from '../../lib/channel-configuration'
import type { ModelMappingBatchSource } from '../model-mapping-batch-dialog'
import {
  computeTaskExtendPluginModels,
  NO_UPSTREAM_MODELS,
  type PrefillGroupOption,
} from './channel-mutate-helpers'

type SavedChannelPreviewBaseline = {
  base_url?: string
  advanced_custom?: string
  header_override?: string
  proxy?: string
}

type UseChannelModelsActionsParams = {
  open: boolean
  isEditing: boolean
  channelId: number | null
  savedChannelType?: number
  savedPreviewBaseline?: SavedChannelPreviewBaseline
  form: UseFormReturn<ChannelFormValues>
  currentType: number
  currentBaseUrl: string | undefined
  currentAdvancedCustom: string | undefined
  currentHeaderOverride: string | undefined
  currentProxy: string | undefined
  previewKey: string | undefined
  previewModels: boolean
  canEditSensitive: boolean
  canOperateChannel: boolean
  hasChannelData: boolean
  currentModelsArray: string[]
  allModelsList: string[]
  basicModels: string[]
  pluginExtensions: TaskPluginOption[]
  allTaskPlugins: TaskPluginOption[]
  modelMappingEntries: Array<{ source: string; target: string }>
  focusFieldError: (section: ChannelConfigurationSection, field: string) => void
}

export function useChannelModelsActions(params: UseChannelModelsActionsParams) {
  const {
    open,
    isEditing,
    channelId,
    savedChannelType,
    savedPreviewBaseline,
    form,
    currentType,
    currentBaseUrl,
    currentAdvancedCustom,
    currentHeaderOverride,
    currentProxy,
    previewKey,
    previewModels,
    canEditSensitive,
    canOperateChannel,
    hasChannelData,
    currentModelsArray,
    allModelsList,
    basicModels,
    pluginExtensions,
    allTaskPlugins,
    modelMappingEntries,
    focusFieldError,
  } = params

  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard()

  // Transform models to multi-select options. Redirected models carry their
  // upstream target as a hint so the picker shows which names are aliases.
  const modelOptions = useMemo(() => {
    const targetBySource = new Map(
      modelMappingEntries.map((entry) => [entry.source, entry.target])
    )
    const allModels = new Set([
      ...allModelsList,
      ...currentModelsArray,
      ...pluginExtensions.flatMap((plugin) => plugin.models),
    ])
    return [...allModels].map((model) => {
      const target = targetBySource.get(model)
      return {
        value: model,
        label: model,
        hint: target
          ? t('Redirects to {{model}}', { model: target })
          : undefined,
      }
    })
  }, [
    allModelsList,
    currentModelsArray,
    pluginExtensions,
    modelMappingEntries,
    t,
  ])

  const modelOptionValues = useMemo(
    () => modelOptions.map((option) => option.value),
    [modelOptions]
  )

  const canDiscoverModels = previewModels ? canEditSensitive : canOperateChannel
  const previewRequest = useMemo<ChannelModelDiscoveryRequest>(() => {
    const useSavedChannel =
      isEditing && savedChannelType === CHANNEL_TYPE_ADVANCED_CUSTOM
    const unchanged = (
      current: string | undefined,
      baseline: string | undefined
    ) =>
      useSavedChannel &&
      savedPreviewBaseline !== undefined &&
      (current ?? '') === (baseline ?? '')

    return {
      kind: 'preview',
      data: {
        type: currentType,
        key: previewKey?.trim() ? previewKey : undefined,
        channel_id: useSavedChannel ? channelId || undefined : undefined,
        base_url: unchanged(currentBaseUrl, savedPreviewBaseline?.base_url)
          ? undefined
          : currentBaseUrl || '',
        advanced_custom: unchanged(
          currentAdvancedCustom,
          savedPreviewBaseline?.advanced_custom
        )
          ? undefined
          : currentAdvancedCustom,
        header_override: unchanged(
          currentHeaderOverride,
          savedPreviewBaseline?.header_override
        )
          ? undefined
          : currentHeaderOverride,
        proxy: unchanged(currentProxy, savedPreviewBaseline?.proxy)
          ? undefined
          : currentProxy,
      },
    }
  }, [
    currentType,
    previewKey,
    isEditing,
    savedChannelType,
    savedPreviewBaseline,
    channelId,
    currentBaseUrl,
    currentAdvancedCustom,
    currentHeaderOverride,
    currentProxy,
  ])
  const savedRequest = useMemo<ChannelModelDiscoveryRequest>(
    () => ({ kind: 'saved', channelId: channelId || 0 }),
    [channelId]
  )
  const discovery = useChannelModelDiscovery({
    enabled:
      open &&
      canDiscoverModels &&
      MODEL_FETCHABLE_TYPES.has(currentType) &&
      (!isEditing || hasChannelData),
    request: previewModels ? previewRequest : savedRequest,
  })

  const upstreamModelList =
    discovery.status === 'success' ? discovery.models : NO_UPSTREAM_MODELS
  const panelTargetModelOptions = useMemo(
    () => [...new Set([...upstreamModelList, ...modelOptionValues])],
    [upstreamModelList, modelOptionValues]
  )
  const batchMappingSource: ModelMappingBatchSource =
    upstreamModelList.length > 0 ? 'upstream' : 'channel'
  const canBatchMap =
    currentModelsArray.length > 0 || upstreamModelList.length > 0

  const updateModels = useCallback(
    (newModels: string[], merge = false) => {
      const finalModels = merge
        ? formatModelsArray([...currentModelsArray, ...newModels])
        : formatModelsArray(newModels)
      form.setValue('models', finalModels)
      return newModels.length
    },
    [currentModelsArray, form]
  )

  const fetchDiscoveredModels = discovery.fetch
  const handleFetchModels = useCallback(async () => {
    const type = form.getValues('type')
    if (!MODEL_FETCHABLE_TYPES.has(type)) {
      toast.error(t('This channel type does not support fetching models'))
      return
    }
    if (!canDiscoverModels) {
      toast.error(t("You don't have necessary permission"))
      return
    }
    if (
      !isEditing &&
      type !== CHANNEL_TYPE_ADVANCED_CUSTOM &&
      !form.getValues('key')?.trim()
    ) {
      form.setError('key', {
        type: 'manual',
        message: ERROR_MESSAGES.REQUIRED_KEY,
      })
      focusFieldError('connection', 'key')
      return
    }
    await fetchDiscoveredModels()
  }, [
    isEditing,
    canDiscoverModels,
    form,
    t,
    focusFieldError,
    fetchDiscoveredModels,
  ])

  const handleFillRelatedModels = useCallback(() => {
    if (!basicModels.length) {
      toast.info(t('No related models available for this channel type'))
      return
    }
    updateModels(basicModels)
    toast.success(
      t('Filled {{count}} related model(s)', { count: basicModels.length })
    )
  }, [basicModels, updateModels, t])

  const handleClearModels = useCallback(() => {
    form.setValue('models', '')
    toast.success(t('Cleared all models'))
  }, [form, t])

  const handleCopyModels = useCallback(async () => {
    const models = form.getValues('models')
    if (!models?.trim()) {
      toast.info(t('No models to copy'))
      return
    }
    await copyToClipboard(models)
  }, [form, copyToClipboard, t])

  const handleAddPrefillGroup = useCallback(
    (group: PrefillGroupOption) => {
      try {
        const items = Array.isArray(group.items)
          ? group.items
          : JSON.parse(group.items)
        if (!Array.isArray(items)) {
          throw new Error('Invalid items format')
        }
        const count = updateModels(items, true)
        toast.success(
          t('Added {{count}} models from "{{name}}"', {
            count,
            name: group.name,
          })
        )
      } catch {
        toast.error(t('Failed to parse group items'))
      }
    },
    [updateModels, t]
  )

  const handleModelsChange = useCallback(
    (selected: string[]) => {
      form.setValue('models', selected.join(','))
    },
    [form]
  )

  const handleTaskExtendPluginKeysChange = useCallback(
    (keys: string[]) => {
      const models = computeTaskExtendPluginModels(
        allTaskPlugins,
        form.getValues('task_extend_plugin_keys') ?? [],
        keys,
        form.getValues('models') || ''
      )
      form.setValue('task_extend_plugin_keys', keys, { shouldDirty: true })
      form.setValue('models', models.join(','), { shouldDirty: true })
    },
    [form, allTaskPlugins]
  )

  return {
    modelOptions,
    modelOptionValues,
    panelTargetModelOptions,
    canDiscoverModels,
    discovery,
    upstreamModelList,
    batchMappingSource,
    canBatchMap,
    updateModels,
    handleFetchModels,
    handleFillRelatedModels,
    handleClearModels,
    handleCopyModels,
    handleAddPrefillGroup,
    handleModelsChange,
    handleTaskExtendPluginKeysChange,
  }
}

export type ChannelModelsActions = ReturnType<typeof useChannelModelsActions>
