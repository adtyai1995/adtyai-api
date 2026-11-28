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
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { getServerErrorMessage } from '@/lib/server-error-message'

import type { ChannelFormValues } from '../../lib'
import type {
  ChannelConfigurationSection,
  ChannelProviderTarget,
} from '../../lib/channel-configuration'
import { ChannelQuickOptions } from '../channel-quick-options'
import { ChannelConfiguration } from './channel-configuration'
import {
  ChannelBasicFields,
  ChannelCredentialsFields,
  ChannelEditorLoadingState,
  ChannelFieldPassthroughCard,
  ChannelModelsTabSection,
  ChannelOtherTabSection,
  ChannelOverrideRulesCard,
  ChannelProviderFields,
  ChannelRequestProcessingCard,
  ChannelRoutingTabSection,
} from './sections'
import type { ChannelModelMappingState } from './use-channel-model-mapping'
import type { ChannelModelsActions } from './use-channel-models-actions'
import type { ChannelMutateConfirmations } from './use-channel-mutate-confirmations'
import type { ChannelMutateLifecycle } from './use-channel-mutate-lifecycle'

type ChannelMutateFormContentProps = {
  open: boolean
  form: UseFormReturn<ChannelFormValues>
  channelId: number | null
  isEditing: boolean
  providerTarget: ChannelProviderTarget | null
  configurationSection: ChannelConfigurationSection
  onSectionChange: (section: ChannelConfigurationSection) => void
  currentType: number
  currentBaseUrl: string | undefined
  currentAdvancedCustom: string | undefined
  vertexKeyType: string | undefined
  multiKeyMode: string | undefined
  isBatchMode: boolean
  supportsMultiKeyAddMode: boolean
  previewModels: boolean
  showProviderPicker: boolean
  sensitiveLocked: boolean
  isSubmitting: boolean
  canConfigureProvider: boolean
  canBindTaskPlugin: boolean
  canRevealChannelKey: boolean
  channelKey: string | null
  isChannelKeyLoading: boolean
  isVerificationActive: boolean
  onRevealKey: () => void
  currentModelsArray: string[]
  lifecycle: ChannelMutateLifecycle
  modelsActions: ChannelModelsActions
  mapping: ChannelModelMappingState
  confirmations: ChannelMutateConfirmations
  onOpenModelConfiguration: (config: { pluginKey?: string }) => void
  onOpenAdvancedCustomEditor: () => void
  onOpenParamOverrideEditor: () => void
}

export function ChannelMutateFormContent(props: ChannelMutateFormContentProps) {
  const { t } = useTranslation()
  const { lifecycle, modelsActions, mapping, confirmations } = props

  if (!props.isEditing && !props.providerTarget) {
    return null
  }
  if (
    props.isEditing &&
    lifecycle.isChannelError &&
    !lifecycle.channelData?.data
  ) {
    return (
      <ErrorState
        title={t('Failed to load channel')}
        description={getServerErrorMessage(
          lifecycle.channelError,
          t('Failed to load channel')
        )}
        onRetry={() => {
          void lifecycle.refetchChannel()
        }}
      />
    )
  }
  if (lifecycle.isChannelDetailLoading) {
    return <ChannelEditorLoadingState />
  }

  return (
    <ChannelConfiguration
      section={props.configurationSection}
      onSectionChange={props.onSectionChange}
      control={props.form.control}
      isEditing={props.isEditing}
      badges={{
        routing: {
          count: mapping.mappingCount,
          label: t('{{count}} model mapping(s)', {
            count: mapping.mappingCount,
          }),
        },
      }}
      connection={
        <>
          <ChannelBasicFields
            control={props.form.control}
            isEditing={props.isEditing}
            currentType={props.currentType}
            sensitiveLocked={props.sensitiveLocked}
          />
          <ChannelProviderFields
            control={props.form.control}
            setValue={props.form.setValue}
            open={props.open}
            currentType={props.currentType}
            currentBaseUrl={props.currentBaseUrl}
            currentAdvancedCustom={props.currentAdvancedCustom}
            vertexKeyType={props.vertexKeyType}
            isBatchMode={props.isBatchMode}
            sensitiveLocked={props.sensitiveLocked}
            baseUrlPlaceholder={lifecycle.baseUrlPlaceholder}
            boundTaskPlugin={lifecycle.boundTaskPlugin}
            onOpenAdvancedCustomEditor={props.onOpenAdvancedCustomEditor}
          >
            <ChannelCredentialsFields
              form={props.form}
              channelId={props.channelId}
              isEditing={props.isEditing}
              isMultiKeyChannel={lifecycle.isMultiKeyChannel}
              isBatchMode={props.isBatchMode}
              multiKeyMode={props.multiKeyMode}
              supportsMultiKeyAddMode={props.supportsMultiKeyAddMode}
              currentType={props.currentType}
              sensitiveLocked={props.sensitiveLocked}
              canRevealChannelKey={props.canRevealChannelKey}
              channelKey={props.channelKey}
              isChannelKeyLoading={props.isChannelKeyLoading}
              isVerificationActive={props.isVerificationActive}
              onRevealKey={props.onRevealKey}
            />
          </ChannelProviderFields>
        </>
      }
      models={
        <ChannelModelsTabSection
          control={props.form.control}
          currentType={props.currentType}
          isEditing={props.isEditing}
          isBatchMode={props.isBatchMode}
          previewModels={props.previewModels}
          showProviderPicker={props.showProviderPicker}
          canConfigureProvider={props.canConfigureProvider}
          canBindTaskPlugin={props.canBindTaskPlugin}
          canHavePluginExtensions={lifecycle.canHavePluginExtensions}
          canDiscoverModels={modelsActions.canDiscoverModels}
          allTaskPlugins={lifecycle.allTaskPlugins}
          taskPluginOptionsSuccess={lifecycle.taskPluginOptionsQuery.isSuccess}
          taskPluginOptionsLoading={lifecycle.taskPluginOptionsQuery.isLoading}
          taskPluginOptionsError={lifecycle.taskPluginOptionsQuery.isError}
          onRetryTaskPlugins={() => {
            void lifecycle.taskPluginOptionsQuery.refetch()
          }}
          pluginExtensions={lifecycle.pluginExtensions}
          currentModelsArray={props.currentModelsArray}
          initialModels={lifecycle.initialModels}
          basicModelsCount={lifecycle.basicModels.length}
          modelOptions={modelsActions.modelOptions}
          modelMappingGuardrail={mapping.modelMappingGuardrail}
          mappingCount={mapping.mappingCount}
          redirectModelList={mapping.redirectModelList}
          redirectModelKeyList={mapping.redirectModelKeyList}
          upstreamAliases={mapping.upstreamAliases}
          discovery={modelsActions.discovery}
          viewportWide={mapping.viewportWide}
          redirectPanelOpen={mapping.redirectPanelOpen}
          prefillGroups={lifecycle.prefillGroups}
          availableGroups={lifecycle.groupsData?.data}
          isLoadingGroups={lifecycle.isLoadingGroups}
          onTaskExtendPluginKeysChange={
            modelsActions.handleTaskExtendPluginKeysChange
          }
          onModelsChange={modelsActions.handleModelsChange}
          onUpdateModels={modelsActions.updateModels}
          onOpenModelConfiguration={props.onOpenModelConfiguration}
          onOpenRoutingSection={() => props.onSectionChange('routing')}
          onFetchModels={modelsActions.handleFetchModels}
          onFetchedRedirect={mapping.handleFetchedRedirect}
          onToggleRedirectPanel={
            mapping.redirectPanelOpen
              ? mapping.closeRedirectPanel
              : mapping.openRedirectPanel
          }
          onOpenUpstreamBatchMapping={() =>
            mapping.setBatchMapping({ source: 'upstream' })
          }
          onFillRelatedModels={modelsActions.handleFillRelatedModels}
          onCopyModels={() => {
            void modelsActions.handleCopyModels()
          }}
          onClearModels={modelsActions.handleClearModels}
          onAddPrefillGroup={modelsActions.handleAddPrefillGroup}
        />
      }
      quickOptions={
        mapping.viewportWide ? null : (
          <ChannelQuickOptions
            channelType={props.currentType}
            sensitiveLocked={props.sensitiveLocked}
            disabled={props.isSubmitting}
            confirmEnablePassthrough={confirmations.confirmEnablePassthrough}
          />
        )
      }
      routing={
        <ChannelRoutingTabSection
          control={props.form.control}
          isSubmitting={props.isSubmitting}
          redirectPanelActive={mapping.redirectPanelActive}
          modelMappingGuardrail={mapping.modelMappingGuardrail}
          currentModelsArray={props.currentModelsArray}
          targetModelOptions={modelsActions.modelOptionValues}
          canBatchMap={modelsActions.canBatchMap}
          mappingDraftRequest={mapping.mappingDraftRequest}
          onDraftRequestHandled={mapping.clearMappingDraftRequest}
          onCloseRedirectPanel={mapping.closeRedirectPanel}
          onOpenBatchMapping={() =>
            mapping.setBatchMapping({
              source: modelsActions.batchMappingSource,
            })
          }
          onAddMissingModels={(missingModels) =>
            modelsActions.updateModels([
              ...props.currentModelsArray,
              ...missingModels,
            ])
          }
          onOpenConnectionSection={() => props.onSectionChange('connection')}
        />
      }
      request={
        <>
          <ChannelOverrideRulesCard
            control={props.form.control}
            isSubmitting={props.isSubmitting}
            sensitiveLocked={props.sensitiveLocked}
            onOpenParamOverrideEditor={props.onOpenParamOverrideEditor}
            confirmEnablePassthrough={confirmations.confirmEnablePassthrough}
          />
          <ChannelRequestProcessingCard
            control={props.form.control}
            currentType={props.currentType}
            sensitiveLocked={props.sensitiveLocked}
            isSubmitting={props.isSubmitting}
            confirmEnablePassthrough={confirmations.confirmEnablePassthrough}
          />
          <ChannelFieldPassthroughCard
            control={props.form.control}
            currentType={props.currentType}
            sensitiveLocked={props.sensitiveLocked}
          />
        </>
      }
      other={
        <ChannelOtherTabSection
          control={props.form.control}
          setValue={props.form.setValue}
          currentType={props.currentType}
          sensitiveLocked={props.sensitiveLocked}
        />
      }
    />
  )
}
