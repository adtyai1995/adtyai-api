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
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'

import { useParamOverrideEditorState } from './param-override-editor-state'
import {
  ParamOverrideLegacyJsonPanel,
  ParamOverrideRawJsonPanel,
} from './param-override-json-panel'
import type { ParamOverrideEditorDialogProps } from './param-override-presets'
import { ParamOverrideRuleEditor } from './param-override-rule-editor'
import { ParamOverrideRulesSidebar } from './param-override-rules-sidebar'
import { ParamOverrideToolbar } from './param-override-toolbar'

export function ParamOverrideEditorDialog(
  props: ParamOverrideEditorDialogProps
) {
  const { t } = useTranslation()
  const editor = useParamOverrideEditorState(props)

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Parameter Override')}
      description={t(
        'Create request parameter override rules with a visual editor or raw JSON.'
      )}
      contentClassName='flex max-h-[min(90dvh,var(--dialog-available-height))] flex-col gap-0 p-0 sm:max-w-5xl'
      headerClassName='border-b px-6 py-4'
      footerClassName='border-t px-6 py-4'
      contentHeight='min(72vh, 720px)'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button variant='brand' type='button' onClick={editor.handleSave}>
            {t('Save')}
          </Button>
        </>
      }
    >
      {/* Toolbar */}
      <ParamOverrideToolbar
        editMode={editor.editMode}
        templatePresetKey={editor.templatePresetKey}
        onSwitchToVisualMode={editor.switchToVisualMode}
        onSwitchToJsonMode={editor.switchToJsonMode}
        onTemplatePresetChange={editor.setTemplatePresetKey}
        onFillTemplate={editor.fillTemplate}
        onReset={editor.resetEditorState}
      />

      {/* Content */}
      <div className='min-h-0 flex-1 overflow-hidden'>
        {editor.editMode === 'visual' &&
          (editor.visualMode === 'legacy' ? (
            <ParamOverrideLegacyJsonPanel
              value={editor.legacyValue}
              onChange={editor.setLegacyValue}
            />
          ) : (
            <div className='flex h-full'>
              {/* Left sidebar */}
              <ParamOverrideRulesSidebar
                operations={editor.operations}
                filteredOperations={editor.filteredOperations}
                operationCount={editor.operationCount}
                topOperationModes={editor.topOperationModes}
                operationSearch={editor.operationSearch}
                selectedOperationId={editor.selectedOperationId}
                onOperationSearchChange={editor.setOperationSearch}
                onSelectOperation={editor.setSelectedOperationId}
                onAddOperation={editor.addOperation}
                onReorderOperations={editor.reorderOperationList}
              />

              {/* Right panel - Rule editor */}
              <div className='flex min-w-0 flex-1 flex-col overflow-y-auto'>
                {editor.selectedOperation ? (
                  <ParamOverrideRuleEditor
                    operation={editor.selectedOperation}
                    operationIndex={editor.selectedOperationIndex}
                    returnErrorDraft={editor.returnErrorDraft}
                    pruneObjectsDraft={editor.pruneObjectsDraft}
                    expandedConditions={editor.expandedConditions}
                    onConditionExpandedChange={editor.setConditionExpanded}
                    updateOperation={editor.updateOperation}
                    duplicateOperation={editor.duplicateOperation}
                    removeOperation={editor.removeOperation}
                    addCondition={editor.addCondition}
                    updateCondition={editor.updateCondition}
                    removeCondition={editor.removeCondition}
                    updateReturnErrorDraft={editor.updateReturnErrorDraft}
                    updatePruneObjectsDraft={editor.updatePruneObjectsDraft}
                    addPruneRule={editor.addPruneRule}
                    updatePruneRule={editor.updatePruneRule}
                    removePruneRule={editor.removePruneRule}
                    expandAllConditions={editor.expandAllConditions}
                    collapseAllConditions={editor.collapseAllConditions}
                  />
                ) : (
                  <div className='flex flex-1 items-center justify-center'>
                    <p className='text-muted-foreground text-sm'>
                      {t('Select a rule to edit.')}
                    </p>
                  </div>
                )}

                {editor.visualValidationError && (
                  <div className='border-t px-4 py-2'>
                    <p className='text-destructive text-xs'>
                      {editor.visualValidationError}
                    </p>
                  </div>
                )}
              </div>
            </div>
          ))}

        {/* JSON mode */}
        {editor.editMode !== 'visual' && (
          <ParamOverrideRawJsonPanel
            value={editor.jsonText}
            error={editor.jsonError}
            onChange={editor.handleJsonChange}
          />
        )}
      </div>
    </Dialog>
  )
}
