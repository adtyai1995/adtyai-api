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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import {
  type ComponentProps,
  useCallback,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
} from '@/components/drawer-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetFooter,
} from '@/components/ui/sheet'
import { ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { useChannelKeyDisclosure } from '../../hooks/use-channel-key-disclosure'
import { useChannelMutateForm } from '../../hooks/use-channel-mutate-form'
import { useChannelPermissions } from '../../hooks/use-channel-permissions'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  channelFormSchema,
  channelsQueryKeys,
  parseModelsString,
  transformChannelToFormDefaults,
  type ChannelFormValues,
} from '../../lib'
import type {
  ChannelConfigurationSection,
  ChannelProviderTarget,
} from '../../lib/channel-configuration'
import type { Channel } from '../../types'
import { useChannels } from '../channels-provider'
import { ModelRedirectPanel } from '../model-redirect-panel'
import { ChannelMutateDialogs } from './channel-mutate-dialogs'
import { ChannelMutateFormContent } from './channel-mutate-form-content'
import { ChannelMutateHeader } from './channel-mutate-header'
import { ChannelProviderPicker } from './channel-provider-picker'
import { useChannelModelMapping } from './use-channel-model-mapping'
import { useChannelModelsActions } from './use-channel-models-actions'
import { useChannelMutateConfirmations } from './use-channel-mutate-confirmations'
import { useChannelMutateLifecycle } from './use-channel-mutate-lifecycle'
import { useChannelMutateSubmit } from './use-channel-mutate-submit'

type ChannelMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: Channel | null
}

export function ChannelMutateDrawer(props: ChannelMutateDrawerProps) {
  const { open, onOpenChange, currentRow } = props
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { setOpen } = useChannels()
  const currentUser = useAuthStore((s) => s.auth.user)
  const {
    canCreate,
    canWrite,
    canSensitiveWrite: canEditSensitive,
    canOperate: canOperateChannel,
    canBindTaskPlugin,
  } = useChannelPermissions()
  const canRevealChannelKey = currentUser?.role === ROLE.SUPER_ADMIN

  const channelFormRef = useRef<HTMLFormElement>(null)
  const providerControlRef = useRef<HTMLButtonElement>(null)
  const [modelConfiguration, setModelConfiguration] = useState<{
    pluginKey?: string
  } | null>(null)
  const [paramOverrideEditorOpen, setParamOverrideEditorOpen] = useState(false)
  const [advancedCustomEditorOpen, setAdvancedCustomEditorOpen] =
    useState(false)
  const [providerTarget, setProviderTarget] =
    useState<ChannelProviderTarget | null>(null)
  const [choosingProvider, setChoosingProvider] = useState(true)
  const [configurationSection, setConfigurationSection] =
    useState<ChannelConfigurationSection>('connection')
  const [pendingErrorFocus, setPendingErrorFocus] = useState<string | null>(
    null
  )

  const focusFieldError = useCallback(
    (section: ChannelConfigurationSection, field: string) => {
      setConfigurationSection(section)
      setPendingErrorFocus(field)
    },
    []
  )
  const clearPendingErrorFocus = useCallback(() => {
    setPendingErrorFocus(null)
  }, [])

  const isEditing = Boolean(currentRow)
  const requestedSide = isEditing ? 'left' : 'right'
  const [drawerSide, setDrawerSide] = useState<'left' | 'right'>(requestedSide)
  // The parent clears currentRow as soon as closing starts. Keep the last
  // open direction until the next opening, including the entire exit animation.
  if (open && drawerSide !== requestedSide) {
    setDrawerSide(requestedSide)
  }

  const channelId = currentRow?.id ?? null
  const sensitiveLocked = isEditing && (!canWrite || !canEditSensitive)
  const canConfigureProvider = isEditing
    ? canWrite && canEditSensitive
    : canCreate
  const showProviderPicker =
    choosingProvider && (!isEditing || Boolean(providerTarget))

  const form = useForm<ChannelFormValues>({
    resolver: zodResolver(channelFormSchema),
    defaultValues: CHANNEL_FORM_DEFAULT_VALUES,
  })

  // Subscribe only to the fields that affect orchestrator rendering or effects.
  const [
    multiKeyMode,
    currentType,
    currentBaseUrl,
    currentTaskPluginKey,
    currentTaskExtendPluginKeys,
    currentModels,
    currentModelMapping,
    vertexKeyType,
    currentAdvancedCustom,
  ] = useWatch({
    control: form.control,
    name: [
      'multi_key_mode',
      'type',
      'base_url',
      'task_plugin_key',
      'task_extend_plugin_keys',
      'models',
      'model_mapping',
      'vertex_key_type',
      'advanced_custom',
    ] as const,
  })

  // Ordinary edits use the saved channel. Advanced Custom retains its existing
  // preview path, which reuses the saved credential on the server.
  const previewModels =
    !isEditing ||
    (currentType === CHANNEL_TYPE_ADVANCED_CUSTOM && canEditSensitive)
  const previewKey = useWatch({
    control: form.control,
    name: 'key',
    disabled: !previewModels,
  })
  const currentHeaderOverride = useWatch({
    control: form.control,
    name: 'header_override',
    disabled: !previewModels,
  })
  const currentProxy = useWatch({
    control: form.control,
    name: 'proxy',
    disabled: !previewModels,
  })

  const isBatchMode =
    multiKeyMode === 'batch' || multiKeyMode === 'multi_to_single'
  const supportsMultiKeyAddMode =
    currentType !== 57 && !(currentType === 41 && vertexKeyType === 'api_key')
  const currentModelsArray = useMemo(
    () => parseModelsString(currentModels),
    [currentModels]
  )

  const { channelKey, isChannelKeyLoading, handleRevealKey, verification } =
    useChannelKeyDisclosure(open, channelId)
  const confirmations = useChannelMutateConfirmations()
  const mapping = useChannelModelMapping({
    form,
    channelFormRef,
    drawerSide,
    currentModelsArray,
    currentModelMapping,
    setConfigurationSection,
  })

  const lifecycle = useChannelMutateLifecycle({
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
    resetModelMappingSync: mapping.resetModelMappingSync,
    providerControlRef,
    form,
    currentType,
    currentBaseUrl,
    currentTaskPluginKey,
    currentTaskExtendPluginKeys,
    multiKeyMode,
    supportsMultiKeyAddMode,
  })

  const savedPreviewBaseline = useMemo(() => {
    const saved = lifecycle.channelData?.data
    if (!isEditing || !saved || saved.type !== CHANNEL_TYPE_ADVANCED_CUSTOM) {
      return undefined
    }
    const defaults = transformChannelToFormDefaults(saved)
    return {
      base_url: defaults.base_url ?? '',
      advanced_custom: defaults.advanced_custom,
      header_override: defaults.header_override,
      proxy: defaults.proxy,
    }
  }, [isEditing, lifecycle.channelData?.data])

  const modelsActions = useChannelModelsActions({
    open,
    isEditing,
    channelId,
    savedChannelType: lifecycle.channelData?.data?.type ?? currentRow?.type,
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
    hasChannelData: Boolean(lifecycle.channelData?.data),
    currentModelsArray,
    allModelsList: lifecycle.allModelsList,
    basicModels: lifecycle.basicModels,
    pluginExtensions: lifecycle.pluginExtensions,
    allTaskPlugins: lifecycle.allTaskPlugins,
    modelMappingEntries: mapping.modelMappingGuardrail.entries,
    focusFieldError,
  })

  const handleSuccess = useCallback(() => {
    queryClient.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
    if (channelId) {
      queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.detail(channelId),
      })
    }
    onOpenChange(false)
    setOpen(null)
  }, [channelId, queryClient, onOpenChange, setOpen])

  const channelMutation = useChannelMutateForm({
    currentRow,
    isEditing,
    isMultiKeyChannel: lifecycle.isMultiKeyChannel,
    onSuccess: handleSuccess,
  })
  const isSubmitting = channelMutation.isPending || form.formState.isSubmitting

  const { onSubmit, onInvalid } = useChannelMutateSubmit({
    form,
    channelFormRef,
    isEditing,
    hasChannelData: Boolean(lifecycle.channelData?.data),
    providerTarget,
    canCreate,
    canWrite,
    sensitiveLocked,
    configurationSection,
    showProviderPicker,
    pendingErrorFocus,
    clearPendingErrorFocus,
    focusFieldError,
    initialModelsRef: lifecycle.initialModelsRef,
    initialModelMappingRef: lifecycle.initialModelMappingRef,
    initialStatusCodeMappingRef: lifecycle.initialStatusCodeMappingRef,
    confirmStatusCodeRisk: confirmations.confirmStatusCodeRisk,
    confirmMissingModelMappings: confirmations.confirmMissingModelMappings,
    mutateAsync: channelMutation.mutateAsync,
  })

  const handleOpenChange = useCallback<
    NonNullable<ComponentProps<typeof Sheet>['onOpenChange']>
  >(
    (v, details) => {
      if (!v && (isSubmitting || verification.isActive)) return
      if (
        !v &&
        showProviderPicker &&
        providerTarget &&
        details.reason === 'escape-key'
      ) {
        details.cancel()
        setChoosingProvider(false)
        return
      }
      onOpenChange(v)
      if (!v) {
        form.reset(CHANNEL_FORM_DEFAULT_VALUES)
      }
    },
    [
      onOpenChange,
      form,
      isSubmitting,
      verification.isActive,
      showProviderPicker,
      providerTarget,
    ]
  )

  return (
    <>
      <Sheet
        open={open && !verification.isActive}
        onOpenChange={handleOpenChange}
      >
        <SheetContent
          side={drawerSide}
          keepMounted={verification.isActive}
          className={sideDrawerContentClassName('sm:max-w-7xl')}
        >
          <ChannelMutateHeader
            form={form}
            isEditing={isEditing}
            hasChannelData={Boolean(lifecycle.channelData?.data)}
            hasChannelError={Boolean(lifecycle.channelError)}
            isChannelDetailLoading={lifecycle.isChannelDetailLoading}
            isSubmitting={isSubmitting}
            showProviderPicker={showProviderPicker}
            providerTarget={providerTarget}
            providerLabel={lifecycle.providerLabel}
            providerControlRef={providerControlRef}
            canConfigureProvider={canConfigureProvider}
            currentType={currentType}
            boundTaskPlugin={lifecycle.boundTaskPlugin}
            sensitiveLocked={sensitiveLocked}
            viewportWide={mapping.viewportWide}
            onToggleProviderPicker={() =>
              setChoosingProvider(!showProviderPicker)
            }
            onPasteConnectionInfo={() => {
              void lifecycle.pasteConnectionInfoFromClipboard()
            }}
            confirmEnablePassthrough={confirmations.confirmEnablePassthrough}
          />

          {showProviderPicker && (
            <ChannelProviderPicker
              isCreating={!isEditing}
              plugins={lifecycle.allTaskPlugins}
              currentProvider={providerTarget}
              canBindPlugin={canBindTaskPlugin}
              loading={lifecycle.taskPluginOptionsQuery.isLoading}
              failed={lifecycle.taskPluginOptionsQuery.isError}
              disabled={isSubmitting || !canConfigureProvider}
              onRetry={() => {
                void lifecycle.taskPluginOptionsQuery.refetch()
              }}
              onSelect={lifecycle.selectProvider}
            />
          )}

          {sensitiveLocked && (
            <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
              <AlertDescription>
                {t(
                  'Sensitive channel settings are read-only for your account.'
                )}{' '}
                {t(
                  'You can still edit operations fields such as models, groups, channel source, and supply cost multiplier.'
                )}
              </AlertDescription>
            </Alert>
          )}

          <Form {...form}>
            <form
              id='channel-form'
              ref={channelFormRef}
              onSubmit={form.handleSubmit(onSubmit, onInvalid)}
              className={sideDrawerFormClassName(
                cn(
                  'gap-5',
                  (!isEditing ||
                    (!lifecycle.isChannelDetailLoading &&
                      lifecycle.channelData?.data)) &&
                    'overflow-hidden',
                  showProviderPicker && 'hidden'
                )
              )}
              hidden={showProviderPicker}
            >
              <ChannelMutateFormContent
                open={open}
                form={form}
                channelId={channelId}
                isEditing={isEditing}
                providerTarget={providerTarget}
                configurationSection={configurationSection}
                onSectionChange={setConfigurationSection}
                currentType={currentType}
                currentBaseUrl={currentBaseUrl}
                currentAdvancedCustom={currentAdvancedCustom}
                vertexKeyType={vertexKeyType}
                multiKeyMode={multiKeyMode}
                isBatchMode={isBatchMode}
                supportsMultiKeyAddMode={supportsMultiKeyAddMode}
                previewModels={previewModels}
                showProviderPicker={showProviderPicker}
                sensitiveLocked={sensitiveLocked}
                isSubmitting={isSubmitting}
                canConfigureProvider={canConfigureProvider}
                canBindTaskPlugin={canBindTaskPlugin}
                canRevealChannelKey={canRevealChannelKey}
                channelKey={channelKey}
                isChannelKeyLoading={isChannelKeyLoading}
                isVerificationActive={verification.isActive}
                onRevealKey={handleRevealKey}
                currentModelsArray={currentModelsArray}
                lifecycle={lifecycle}
                modelsActions={modelsActions}
                mapping={mapping}
                confirmations={confirmations}
                onOpenModelConfiguration={setModelConfiguration}
                onOpenAdvancedCustomEditor={() =>
                  setAdvancedCustomEditorOpen(true)
                }
                onOpenParamOverrideEditor={() =>
                  setParamOverrideEditorOpen(true)
                }
              />
            </form>
          </Form>

          <SheetFooter className={sideDrawerFooterClassName()}>
            {showProviderPicker && providerTarget ? (
              <Button
                type='button'
                variant='outline'
                disabled={isSubmitting}
                onClick={() => setChoosingProvider(false)}
              >
                {t('Cancel')}
              </Button>
            ) : (
              <SheetClose
                render={<Button variant='outline' disabled={isSubmitting} />}
              >
                {t('Cancel')}
              </SheetClose>
            )}
            {!showProviderPicker && (
              <Button
                variant='brand'
                form='channel-form'
                type='submit'
                disabled={
                  isSubmitting ||
                  (isEditing ? !canWrite : !canCreate) ||
                  (isEditing && !lifecycle.channelData?.data)
                }
              >
                {isSubmitting && (
                  <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                )}
                {isEditing ? t('Update Channel') : t('Create Channel')}
              </Button>
            )}
          </SheetFooter>

          {mapping.redirectPanelActive && mapping.redirectPanelPlacement && (
            <ModelRedirectPanel
              defaultPosition={{
                x: mapping.redirectPanelPlacement.x,
                y: mapping.redirectPanelPlacement.y,
              }}
              width={mapping.redirectPanelPlacement.width}
              onClose={mapping.closeRedirectPanel}
              mappingCount={mapping.mappingCount}
              mappingValue={currentModelMapping || ''}
              onMappingChange={mapping.handlePanelMappingChange}
              onMappingCommit={mapping.handlePanelMappingCommit}
              onBatchAdd={() =>
                mapping.setBatchMapping({
                  source: modelsActions.batchMappingSource,
                })
              }
              syncModels={mapping.redirectSyncModels}
              onSyncModelsChange={mapping.setRedirectSyncModels}
              sourceModelOptions={modelsActions.modelOptionValues}
              targetModelOptions={modelsActions.panelTargetModelOptions}
              draftRequest={mapping.mappingDraftRequest}
              onDraftRequestHandled={mapping.clearMappingDraftRequest}
              disabled={isSubmitting}
            />
          )}
        </SheetContent>
      </Sheet>

      <ChannelMutateDialogs
        open={open}
        form={form}
        currentType={currentType}
        currentModelsArray={currentModelsArray}
        upstreamModelList={modelsActions.upstreamModelList}
        pluginExtensions={lifecycle.pluginExtensions}
        sensitiveLocked={sensitiveLocked}
        currentAdvancedCustom={currentAdvancedCustom}
        modelConfiguration={modelConfiguration}
        onCloseModelConfiguration={() => setModelConfiguration(null)}
        onModelsChange={modelsActions.handleModelsChange}
        paramOverrideEditorOpen={paramOverrideEditorOpen}
        onParamOverrideEditorOpenChange={setParamOverrideEditorOpen}
        advancedCustomEditorOpen={advancedCustomEditorOpen}
        onAdvancedCustomEditorOpenChange={setAdvancedCustomEditorOpen}
        verificationDialogProps={verification.dialogProps}
        mapping={mapping}
        confirmations={confirmations}
      />
    </>
  )
}
