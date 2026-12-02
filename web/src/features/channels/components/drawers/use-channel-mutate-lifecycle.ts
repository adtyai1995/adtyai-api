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
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useAuthQuery } from '@/hooks/use-auth-query'
import {
  parseChannelConnectionInfo,
  type ChannelConnectionInfo,
} from '@/lib/channel-connection-info'
import { compareGroupNames } from '@/lib/group-name-order'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getAllModels,
  getChannel,
  getChannelDefaultBaseURLs,
  getGroups,
  getPrefillGroups,
  getTaskPluginOptions,
} from '../../api'
import { CHANNEL_TYPE_OPTIONS, CHANNEL_TYPE_TASK_PLUGIN } from '../../constants'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelsQueryKeys,
  formatModelsArray,
  parseModelsString,
  transformChannelToFormDefaults,
  type ChannelFormValues,
} from '../../lib'
import type {
  ChannelConfigurationSection,
  ChannelProviderTarget,
} from '../../lib/channel-configuration'
import {
  getChannelPluginExtensions,
  supportsChannelPluginExtensions,
} from '../../lib/channel-plugin-extensions'
import { nextTaskPluginBaseUrl } from '../../lib/task-plugin-base-url'
import { resolveBaseUrlPlaceholder } from './channel-mutate-helpers'

type UseChannelMutateLifecycleParams = {
  open: boolean
  isEditing: boolean
  channelId: number | null
  showProviderPicker: boolean
  canBindTaskPlugin: boolean
  canConfigureProvider: boolean
  providerTarget: ChannelProviderTarget | null
  setProviderTarget: (target: ChannelProviderTarget | null) => void
  setChoosingProvider: (choosing: boolean) => void
  setConfigurationSection: (section: ChannelConfigurationSection) => void
  setModelConfiguration: (config: { pluginKey?: string } | null) => void
  clearPendingErrorFocus: () => void
  resetModelMappingSync: (mapping?: string, modelsValue?: string) => void
  providerControlRef: RefObject<HTMLButtonElement | null>
  form: UseFormReturn<ChannelFormValues>
  currentType: number
  currentBaseUrl: string | undefined
  currentTaskPluginKey: string | undefined
  currentTaskExtendPluginKeys: string[] | undefined
  multiKeyMode: string | undefined
  supportsMultiKeyAddMode: boolean
}

export function useChannelMutateLifecycle(
  params: UseChannelMutateLifecycleParams
) {
  const {
    open,
    isEditing,
    channelId,
    showProviderPicker,
    canBindTaskPlugin,
    canConfigureProvider,
    providerTarget,
    setProviderTarget,
    setChoosingProvider,
    setConfigurationSection,
    setModelConfiguration,
    clearPendingErrorFocus,
    resetModelMappingSync,
    providerControlRef,
    form,
    currentType,
    currentBaseUrl,
    currentTaskPluginKey,
    currentTaskExtendPluginKeys,
    multiKeyMode,
    supportsMultiKeyAddMode,
  } = params

  const { t } = useTranslation()
  const initialModelsRef = useRef<string[]>([])
  const [initialModels, setInitialModels] = useState<string[]>([])
  const initialModelMappingRef = useRef<string>('')
  const initialStatusCodeMappingRef = useRef<string>('')
  const loadedForm = useRef<{ channelId: number; snapshot: string } | null>(
    null
  )
  const previousProviderPicker = useRef(false)

  useEffect(() => {
    if (open && previousProviderPicker.current && !showProviderPicker) {
      providerControlRef.current?.focus({ preventScroll: true })
    }
    previousProviderPicker.current = showProviderPicker
  }, [open, showProviderPicker, providerControlRef])

  const { data: defaultBaseURLs } = useAuthQuery({
    queryKey: channelsQueryKeys.defaultBaseURLs(),
    // Optional hints must not trigger the global error-page redirect.
    queryFn: () => getChannelDefaultBaseURLs().catch(() => null),
    enabled: open,
    staleTime: 5 * 60 * 1000,
  })

  const {
    data: channelData,
    isLoading: isChannelLoading,
    isError: isChannelError,
    error: channelError,
    refetch: refetchChannel,
  } = useAuthQuery({
    queryKey: channelsQueryKeys.detail(channelId || 0),
    queryFn: async () => requireServerSuccess(await getChannel(channelId || 0)),
    enabled: open && isEditing && Boolean(channelId),
    meta: { errorToast: false },
  })

  const { data: groupsData, isLoading: isLoadingGroups } = useAuthQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    enabled: open && !showProviderPicker,
    staleTime: 0,
  })

  const { data: allModelsData } = useAuthQuery({
    queryKey: ['channel_models'],
    queryFn: async () => requireServerSuccess(await getAllModels()),
    enabled: open && !showProviderPicker,
  })

  const { data: prefillGroupsData } = useAuthQuery({
    queryKey: ['prefill_groups', 'model'],
    queryFn: async () => requireServerSuccess(await getPrefillGroups('model')),
    enabled: open && !showProviderPicker,
  })

  const taskPluginOptionsQuery = useAuthQuery({
    queryKey: ['task-plugin-options'],
    queryFn: async () => requireServerSuccess(await getTaskPluginOptions()),
    enabled: open && canBindTaskPlugin,
    meta: { errorToast: false },
  })

  const isMultiKeyChannel =
    isEditing && channelData?.data?.channel_info?.is_multi_key === true
  const isChannelDetailLoading = isEditing && isChannelLoading

  const baseUrlPlaceholder = resolveBaseUrlPlaceholder(
    currentType,
    defaultBaseURLs,
    t
  )

  const allModelsList = useMemo(
    () => allModelsData?.data?.map((model) => model.id).filter(Boolean) || [],
    [allModelsData]
  )
  const basicModels = useMemo(() => {
    if (!allModelsList.length) return []
    if (currentType === 1) {
      return allModelsList.filter(
        (model) => model.startsWith('gpt-') || model.startsWith('text-')
      )
    }
    return allModelsList
  }, [allModelsList, currentType])

  const prefillGroups = useMemo(
    () =>
      [...(prefillGroupsData?.data ?? [])].sort((a, b) =>
        compareGroupNames(a.name, b.name)
      ),
    [prefillGroupsData]
  )

  const currentTypeLabel = useMemo(
    () =>
      CHANNEL_TYPE_OPTIONS.find((option) => option.value === currentType)
        ?.label || `#${currentType}`,
    [currentType]
  )

  const allTaskPlugins = useMemo(
    () => taskPluginOptionsQuery.data ?? [],
    [taskPluginOptionsQuery.data]
  )

  const canHavePluginExtensions = supportsChannelPluginExtensions(currentType)
  const pluginExtensions = useMemo(() => {
    if (!canBindTaskPlugin || !taskPluginOptionsQuery.isSuccess) return []
    return getChannelPluginExtensions(
      currentType,
      taskPluginOptionsQuery.data,
      currentTaskExtendPluginKeys
    )
  }, [
    canBindTaskPlugin,
    currentType,
    currentTaskExtendPluginKeys,
    taskPluginOptionsQuery.isSuccess,
    taskPluginOptionsQuery.data,
  ])

  const boundTaskPlugin =
    currentType === CHANNEL_TYPE_TASK_PLUGIN
      ? taskPluginOptionsQuery.data?.find(
          (item) => item.key === currentTaskPluginKey
        )
      : undefined
  const providerLabel =
    boundTaskPlugin?.name ||
    (currentType === CHANNEL_TYPE_TASK_PLUGIN && currentTaskPluginKey) ||
    t(currentTypeLabel)

  // Load channel data into form when editing
  useEffect(() => {
    if (!open) {
      setModelConfiguration(null)
      form.reset(CHANNEL_FORM_DEFAULT_VALUES)
      loadedForm.current = null
      setProviderTarget(null)
      setChoosingProvider(true)
      setConfigurationSection('connection')
      clearPendingErrorFocus()
      resetModelMappingSync()
      return
    }
    if (isEditing && channelData?.data) {
      const isNewChannel = loadedForm.current?.channelId !== channelId
      // Model selectors also change values without setting RHF's dirty flag.
      // Refresh untouched forms, while retaining every kind of unsaved input.
      if (
        !isNewChannel &&
        loadedForm.current?.snapshot !== JSON.stringify(form.getValues())
      ) {
        return
      }
      const defaults = transformChannelToFormDefaults(channelData.data)
      form.reset(defaults)
      resetModelMappingSync(defaults.model_mapping, defaults.models)
      loadedForm.current = {
        channelId: channelData.data.id,
        snapshot: JSON.stringify(form.getValues()),
      }
      setProviderTarget(
        defaults.type === CHANNEL_TYPE_TASK_PLUGIN
          ? { kind: 'plugin', key: defaults.task_plugin_key || '' }
          : { kind: 'builtin', type: defaults.type }
      )
      if (isNewChannel) {
        setModelConfiguration(null)
        setChoosingProvider(false)
        setConfigurationSection('connection')
        clearPendingErrorFocus()
      }
      const parsedInitialModels = parseModelsString(
        channelData.data.models || ''
      )
      initialModelsRef.current = parsedInitialModels
      setInitialModels(parsedInitialModels)
      initialModelMappingRef.current = channelData.data.model_mapping || ''
      initialStatusCodeMappingRef.current =
        channelData.data.status_code_mapping || ''
    } else if (!isEditing) {
      form.reset(CHANNEL_FORM_DEFAULT_VALUES)
      resetModelMappingSync()
      initialModelsRef.current = []
      setInitialModels([])
      initialModelMappingRef.current = ''
      initialStatusCodeMappingRef.current = ''
    }
  }, [
    isEditing,
    channelId,
    channelData,
    form,
    open,
    resetModelMappingSync,
    clearPendingErrorFocus,
    setModelConfiguration,
    setProviderTarget,
    setChoosingProvider,
    setConfigurationSection,
  ])

  const autoFilledBaseUrlRef = useRef<string | null>(null)

  // Handle type change - set default values for specific types
  useEffect(() => {
    if (isEditing) return
    if (currentType === 45) {
      const currentBaseUrlValue = form.getValues('base_url')
      if (!currentBaseUrlValue) {
        autoFilledBaseUrlRef.current = 'https://ark.cn-beijing.volces.com'
        form.setValue('base_url', 'https://ark.cn-beijing.volces.com')
      }
    }
  }, [currentType, isEditing, form])

  useEffect(() => {
    if (isEditing || supportsMultiKeyAddMode) return
    if (multiKeyMode && multiKeyMode !== 'single') {
      form.setValue('multi_key_mode', 'single', {
        shouldDirty: true,
        shouldValidate: true,
      })
    }
  }, [form, isEditing, multiKeyMode, supportsMultiKeyAddMode])

  // Validate base_url - warn if it ends with /v1
  useEffect(() => {
    if (!currentBaseUrl || !currentBaseUrl.endsWith('/v1')) return
    const timer = setTimeout(() => {
      toast.warning(
        t(
          'Warning: Base URL should not end with /v1. The system will handle it automatically. This may cause request failures.'
        ),
        { duration: 5000 }
      )
    }, 500)
    return () => clearTimeout(timer)
  }, [currentBaseUrl, t])

  const applyConnectionInfo = useCallback(
    (connectionInfo: ChannelConnectionInfo) => {
      form.setValue('key', connectionInfo.key, {
        shouldDirty: true,
        shouldValidate: true,
      })
      form.setValue('base_url', connectionInfo.url, {
        shouldDirty: true,
        shouldValidate: true,
      })
      toast.success(t('Connection info filled in'))
    },
    [form, t]
  )

  const pasteConnectionInfoFromClipboard = useCallback(async () => {
    if (typeof navigator === 'undefined' || !navigator.clipboard?.readText) {
      toast.error(t('Unable to read clipboard'))
      return
    }
    try {
      const text = await navigator.clipboard.readText()
      const parsed = parseChannelConnectionInfo(text)
      if (parsed) {
        applyConnectionInfo(parsed)
        return
      }
      toast.info(t('No connection info found in clipboard'))
    } catch {
      toast.error(t('Unable to read clipboard'))
    }
  }, [applyConnectionInfo, t])

  const selectProvider = useCallback(
    (target: ChannelProviderTarget) => {
      if (!canConfigureProvider) return
      if (
        (target.kind === 'builtin' &&
          providerTarget?.kind === 'builtin' &&
          target.type === providerTarget.type) ||
        (target.kind === 'plugin' &&
          providerTarget?.kind === 'plugin' &&
          target.key === providerTarget.key)
      ) {
        setChoosingProvider(false)
        return
      }
      if (target.kind === 'plugin') {
        if (!canBindTaskPlugin) return
        const plugin = taskPluginOptionsQuery.data?.find(
          (item) => item.key === target.key
        )
        if (!plugin) return
        const previousPlugin = taskPluginOptionsQuery.data?.find(
          (item) => item.key === form.getValues('task_plugin_key')
        )
        form.setValue('type', CHANNEL_TYPE_TASK_PLUGIN, { shouldDirty: true })
        form.setValue('task_plugin_key', plugin.key, { shouldDirty: true })
        if (!isEditing && !providerTarget && !form.getValues('name').trim()) {
          form.setValue('name', plugin.name)
        }
        if (plugin.models.length) {
          form.setValue('models', formatModelsArray(plugin.models), {
            shouldDirty: true,
          })
        }
        const baseUrl = nextTaskPluginBaseUrl(
          form.getValues('base_url'),
          previousPlugin?.baseUrl,
          plugin.baseUrl
        )
        if (baseUrl !== null) {
          autoFilledBaseUrlRef.current = baseUrl || null
          form.setValue('base_url', baseUrl, {
            shouldDirty: true,
            shouldValidate: true,
          })
        }
      } else {
        if (
          !Number.isSafeInteger(target.type) ||
          target.type <= 0 ||
          target.type === CHANNEL_TYPE_TASK_PLUGIN
        ) {
          return
        }
        const currentUrl = (form.getValues('base_url') || '').trim()
        const previousPlugin =
          providerTarget?.kind === 'plugin'
            ? taskPluginOptionsQuery.data?.find(
                (item) => item.key === providerTarget.key
              )
            : undefined
        const previousAutoUrl =
          autoFilledBaseUrlRef.current ||
          previousPlugin?.baseUrl?.trim() ||
          (providerTarget?.kind === 'builtin' && providerTarget.type === 45
            ? 'https://ark.cn-beijing.volces.com'
            : '')
        form.setValue('type', target.type, { shouldDirty: true })
        if (target.type === 45) {
          if (!currentUrl || (!isEditing && currentUrl === previousAutoUrl)) {
            autoFilledBaseUrlRef.current = 'https://ark.cn-beijing.volces.com'
            form.setValue('base_url', 'https://ark.cn-beijing.volces.com', {
              shouldDirty: true,
              shouldValidate: true,
            })
          }
        } else if (
          !isEditing &&
          currentUrl &&
          previousAutoUrl &&
          currentUrl === previousAutoUrl
        ) {
          autoFilledBaseUrlRef.current = null
          form.setValue('base_url', '', {
            shouldDirty: true,
            shouldValidate: true,
          })
        }
        if (!isEditing && !providerTarget && !form.getValues('name').trim()) {
          const label = CHANNEL_TYPE_OPTIONS.find(
            (option) => option.value === target.type
          )?.label
          form.setValue('name', label ? t(label) : `#${target.type}`)
        }
      }
      setProviderTarget(target)
      setChoosingProvider(false)
    },
    [
      canBindTaskPlugin,
      canConfigureProvider,
      providerTarget,
      isEditing,
      form,
      t,
      taskPluginOptionsQuery.data,
      setProviderTarget,
      setChoosingProvider,
    ]
  )

  return {
    channelData,
    isChannelError,
    channelError,
    refetchChannel,
    isChannelDetailLoading,
    isMultiKeyChannel,
    groupsData,
    isLoadingGroups,
    allModelsList,
    basicModels,
    prefillGroups,
    allTaskPlugins,
    taskPluginOptionsQuery,
    canHavePluginExtensions,
    pluginExtensions,
    boundTaskPlugin,
    providerLabel,
    baseUrlPlaceholder,
    initialModels,
    initialModelsRef,
    initialModelMappingRef,
    initialStatusCodeMappingRef,
    selectProvider,
    pasteConnectionInfoFromClipboard,
  }
}

export type ChannelMutateLifecycle = ReturnType<
  typeof useChannelMutateLifecycle
>
