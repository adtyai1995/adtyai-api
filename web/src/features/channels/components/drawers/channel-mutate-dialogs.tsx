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
import type { ComponentProps } from 'react'
import type { UseFormReturn } from 'react-hook-form'

import { SecureVerificationDialog } from '@/features/auth/secure-verification'

import type { TaskPluginOption } from '../../api'
import type { ChannelFormValues } from '../../lib'
import { AdvancedCustomEditorDialog } from '../dialogs/advanced-custom-editor-dialog'
import { ConfigureModelsDialog } from '../dialogs/configure-models-dialog'
import { MissingModelsConfirmationDialog } from '../dialogs/missing-models-confirmation-dialog'
import { ParamOverrideEditorDialog } from '../dialogs/param-override-editor-dialog'
import { PassthroughWarningDialog } from '../dialogs/passthrough-warning-dialog'
import { StatusCodeRiskDialog } from '../dialogs/status-code-risk-dialog'
import { ModelMappingBatchDialog } from '../model-mapping-batch-dialog'
import type { ChannelModelMappingState } from './use-channel-model-mapping'
import type { ChannelMutateConfirmations } from './use-channel-mutate-confirmations'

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

      <SecureVerificationDialog {...props.verificationDialogProps} />

      <MissingModelsConfirmationDialog
        open={confirmations.missingModelsDialogOpen}
        missingModels={confirmations.missingModelsList}
        onConfirm={confirmations.handleMissingModelsAction}
        onOpenChange={confirmations.setMissingModelsDialogOpen}
      />

      <StatusCodeRiskDialog
        open={confirmations.statusCodeRiskOpen}
        onOpenChange={(v) => {
          if (!v) confirmations.handleStatusCodeRiskAction(false)
        }}
        detailItems={confirmations.statusCodeRiskDetailItems}
        onConfirm={() => confirmations.handleStatusCodeRiskAction(true)}
      />

      <PassthroughWarningDialog
        channelType={props.currentType}
        open={confirmations.passthroughWarningKind !== null}
        kind={confirmations.passthroughWarningKind}
        onOpenChange={(v) => {
          if (!v) confirmations.handlePassthroughWarningAction(false)
        }}
        handleConfirm={() => confirmations.handlePassthroughWarningAction(true)}
      />
    </>
  )
}
