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
import { lazy, Suspense, type ComponentProps } from 'react'
import type { UseFormReturn } from 'react-hook-form'

import { SecureVerificationDialog } from '@/features/auth/secure-verification'

import type { TaskPluginOption } from '../../api'
import type { ChannelFormValues } from '../../lib'
import type { ChannelModelMappingState } from './use-channel-model-mapping'
import type { ChannelMutateConfirmations } from './use-channel-mutate-confirmations'

const AdvancedCustomEditorDialog = lazy(() =>
  import('../dialogs/advanced-custom-editor-dialog').then((m) => ({
    default: m.AdvancedCustomEditorDialog,
  }))
)
const ConfigureModelsDialog = lazy(() =>
  import('../dialogs/configure-models-dialog').then((m) => ({
    default: m.ConfigureModelsDialog,
  }))
)
const MissingModelsConfirmationDialog = lazy(() =>
  import('../dialogs/missing-models-confirmation-dialog').then((m) => ({
    default: m.MissingModelsConfirmationDialog,
  }))
)
const ParamOverrideEditorDialog = lazy(() =>
  import('../dialogs/param-override-editor-dialog').then((m) => ({
    default: m.ParamOverrideEditorDialog,
  }))
)
const PassthroughWarningDialog = lazy(() =>
  import('../dialogs/passthrough-warning-dialog').then((m) => ({
    default: m.PassthroughWarningDialog,
  }))
)
const StatusCodeRiskDialog = lazy(() =>
  import('../dialogs/status-code-risk-dialog').then((m) => ({
    default: m.StatusCodeRiskDialog,
  }))
)
const ModelMappingBatchDialog = lazy(() =>
  import('../model-mapping-batch-dialog').then((m) => ({
    default: m.ModelMappingBatchDialog,
  }))
)

type ChannelMutateDialogsProps = {
  open: boolean
  form: UseFormReturn<ChannelFormValues>
  currentType: number
  currentModelsArray: string[]
  upstreamModelList: string[]
  pluginExtensions: TaskPluginOption[]
  sensitiveLocked: boolean
  currentAdvancedCustom: string | undefined
  modelConfiguration: { pluginKey?: string } | null
  onCloseModelConfiguration: () => void
  onModelsChange: (selected: string[]) => void
  paramOverrideEditorOpen: boolean
  onParamOverrideEditorOpenChange: (open: boolean) => void
  advancedCustomEditorOpen: boolean
  onAdvancedCustomEditorOpenChange: (open: boolean) => void
  verificationDialogProps: ComponentProps<typeof SecureVerificationDialog>
  mapping: ChannelModelMappingState
  confirmations: ChannelMutateConfirmations
}

export function ChannelMutateDialogs(props: ChannelMutateDialogsProps) {
  const { mapping, confirmations } = props

  return (
    <>
      <Suspense fallback={null}>
        {props.open && props.modelConfiguration && (
          <ConfigureModelsDialog
            open
            models={props.currentModelsArray}
            plugins={props.pluginExtensions}
            initialPluginKey={props.modelConfiguration.pluginKey}
            onOpenChange={(nextOpen) => {
              if (!nextOpen) props.onCloseModelConfiguration()
            }}
            onApply={props.onModelsChange}
            onRedirect={(model) => mapping.requestMappingDraft(model, '')}
          />
        )}

        {props.open && mapping.batchMapping && (
          <ModelMappingBatchDialog
            open
            upstreamModels={props.upstreamModelList}
            channelModels={props.currentModelsArray}
            initialSource={mapping.batchMapping.source}
            onOpenChange={(nextOpen) => {
              if (!nextOpen) mapping.setBatchMapping(null)
            }}
            onApply={mapping.handleBatchMappingApply}
          />
        )}

        {props.paramOverrideEditorOpen && !props.sensitiveLocked && (
          <ParamOverrideEditorDialog
            open={props.paramOverrideEditorOpen}
            value={props.form.getValues('param_override') || ''}
            onOpenChange={props.onParamOverrideEditorOpenChange}
            onSave={(nextValue) => {
              props.form.setValue('param_override', nextValue, {
                shouldDirty: true,
                shouldValidate: true,
              })
            }}
          />
        )}

        {props.advancedCustomEditorOpen && !props.sensitiveLocked && (
          <AdvancedCustomEditorDialog
            open={props.advancedCustomEditorOpen}
            value={props.currentAdvancedCustom || ''}
            onOpenChange={props.onAdvancedCustomEditorOpenChange}
            onSave={(nextValue) => {
              props.form.setValue('advanced_custom', nextValue, {
                shouldDirty: true,
                shouldValidate: true,
              })
            }}
          />
        )}

        {confirmations.missingModelsDialogOpen && (
          <MissingModelsConfirmationDialog
            open
            missingModels={confirmations.missingModelsList}
            onConfirm={confirmations.handleMissingModelsAction}
            onOpenChange={confirmations.setMissingModelsDialogOpen}
          />
        )}

        {confirmations.statusCodeRiskOpen && (
          <StatusCodeRiskDialog
            open
            onOpenChange={(v) => {
              if (!v) confirmations.handleStatusCodeRiskAction(false)
            }}
            detailItems={confirmations.statusCodeRiskDetailItems}
            onConfirm={() => confirmations.handleStatusCodeRiskAction(true)}
          />
        )}

        {confirmations.passthroughWarningKind !== null && (
          <PassthroughWarningDialog
            channelType={props.currentType}
            open
            kind={confirmations.passthroughWarningKind}
            onOpenChange={(v) => {
              if (!v) confirmations.handlePassthroughWarningAction(false)
            }}
            handleConfirm={() =>
              confirmations.handlePassthroughWarningAction(true)
            }
          />
        )}
      </Suspense>

      <SecureVerificationDialog {...props.verificationDialogProps} />
    </>
  )
}
