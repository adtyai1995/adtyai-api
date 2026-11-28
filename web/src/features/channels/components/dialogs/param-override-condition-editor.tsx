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
import { ChevronDown, ChevronUp, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'

import {
  CONDITION_MODE_OPTIONS,
  type ParamOverrideCondition,
} from './param-override-presets'

type ParamOverrideConditionsSectionProps = {
  operationId: string
  logic: string
  conditions: ParamOverrideCondition[]
  expandedConditions: Record<string, boolean>
  onLogicChange: (logic: string) => void
  onConditionExpandedChange: (conditionId: string, expanded: boolean) => void
  onExpandAll: () => void
  onCollapseAll: () => void
  onAddCondition: (operationId: string) => void
  onUpdateCondition: (
    operationId: string,
    conditionId: string,
    patch: Partial<ParamOverrideCondition>
  ) => void
  onRemoveCondition: (operationId: string, conditionId: string) => void
}

export function ParamOverrideConditionsSection(
  props: ParamOverrideConditionsSectionProps
) {
  const { t } = useTranslation()

  return (
    <div className='rounded-lg border p-3'>
      <div className='mb-2 flex items-center justify-between'>
        <div className='flex items-center gap-2'>
          <span className='text-sm font-medium'>{t('Conditions')}</span>
          <Select
            items={[
              { value: 'OR', label: t('Match Any (OR)') },
              { value: 'AND', label: t('Match All (AND)') },
            ]}
            value={props.logic || 'OR'}
            onValueChange={(v) => v !== null && props.onLogicChange(v)}
          >
            <SelectTrigger className='h-7 w-[120px] text-xs'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='OR'>{t('Match Any (OR)')}</SelectItem>
                <SelectItem value='AND'>{t('Match All (AND)')}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>
        <div className='flex items-center gap-1'>
          {props.conditions.length > 0 && (
            <>
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='h-7 text-xs'
                onClick={props.onExpandAll}
              >
                <ChevronDown className='mr-1 h-3 w-3' />
                {t('Expand All')}
              </Button>
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='h-7 text-xs'
                onClick={props.onCollapseAll}
              >
                <ChevronUp className='mr-1 h-3 w-3' />
                {t('Collapse All')}
              </Button>
            </>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='h-7 text-xs'
            onClick={() => props.onAddCondition(props.operationId)}
          >
            <Plus className='mr-1 h-3 w-3' />
            {t('Add Condition')}
          </Button>
        </div>
      </div>

      {props.conditions.length === 0 ? (
        <p className='text-dim text-[12.5px]'>
          {t('When no conditions are set, the operation always executes.')}
        </p>
      ) : (
        <div className='space-y-2'>
          {props.conditions.map((condition, conditionIndex) => (
            <ParamOverrideConditionEditor
              key={condition.id}
              condition={condition}
              conditionIndex={conditionIndex}
              operationId={props.operationId}
              expanded={props.expandedConditions[condition.id] ?? false}
              onExpandedChange={(expanded) =>
                props.onConditionExpandedChange(condition.id, expanded)
              }
              updateCondition={props.onUpdateCondition}
              removeCondition={props.onRemoveCondition}
            />
          ))}
        </div>
      )}
    </div>
  )
}

type ParamOverrideConditionEditorProps = {
  condition: ParamOverrideCondition
  conditionIndex: number
  operationId: string
  expanded: boolean
  onExpandedChange: (expanded: boolean) => void
  updateCondition: (
    operationId: string,
    conditionId: string,
    patch: Partial<ParamOverrideCondition>
  ) => void
  removeCondition: (operationId: string, conditionId: string) => void
}

export function ParamOverrideConditionEditor(
  props: ParamOverrideConditionEditorProps
) {
  const { t } = useTranslation()
  const condition = props.condition

  return (
    <Collapsible open={props.expanded} onOpenChange={props.onExpandedChange}>
      <div className='rounded-md border'>
        <CollapsibleTrigger className='hover:bg-muted/50 flex w-full items-center justify-between px-3 py-2'>
          <div className='flex items-center gap-2'>
            <Badge variant='outline' className='text-[10px]'>
              C{props.conditionIndex + 1}
            </Badge>
            <span className='text-muted-foreground text-xs'>
              {condition.path || t('Path not set')}
            </span>
          </div>
          {props.expanded ? (
            <ChevronUp className='text-muted-foreground h-3.5 w-3.5' />
          ) : (
            <ChevronDown className='text-muted-foreground h-3.5 w-3.5' />
          )}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <div className='space-y-3 border-t px-3 py-3'>
            <div className='flex items-center justify-between'>
              <span className='text-muted-foreground text-xs'>
                {t('Condition Settings')}
              </span>
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className='text-destructive hover:text-destructive h-7 text-xs'
                onClick={() =>
                  props.removeCondition(props.operationId, condition.id)
                }
              >
                <Trash2 className='mr-1 h-3 w-3' />
                {t('Delete Condition')}
              </Button>
            </div>
            <div className='grid gap-2 sm:grid-cols-3'>
              <div className='space-y-1'>
                <label className='text-[10px] font-medium'>
                  {t('Field Path')}
                </label>
                <Input
                  value={condition.path}
                  onChange={(e) =>
                    props.updateCondition(props.operationId, condition.id, {
                      path: e.target.value,
                    })
                  }
                  placeholder='model'
                  className='h-8 text-xs'
                />
              </div>
              <div className='space-y-1'>
                <label className='text-[10px] font-medium'>
                  {t('Match Mode')}
                </label>
                <Combobox
                  aria-label={t('Match Mode')}
                  options={CONDITION_MODE_OPTIONS.map((o) => ({
                    value: o.value,
                    label: t(o.label),
                  }))}
                  value={condition.mode}
                  onValueChange={(v) =>
                    v !== null &&
                    props.updateCondition(props.operationId, condition.id, {
                      mode: v,
                    })
                  }
                  className='h-8 text-xs'
                />
              </div>
              <div className='space-y-1'>
                <label className='text-[10px] font-medium'>
                  {t('Match Value')}
                </label>
                <Input
                  aria-label={t('Match Value')}
                  value={condition.value_text}
                  onChange={(e) =>
                    props.updateCondition(props.operationId, condition.id, {
                      value_text: e.target.value,
                    })
                  }
                  placeholder={condition.mode === 'regex' ? '^gpt-' : 'gpt'}
                  className='h-8 text-xs'
                />
              </div>
            </div>
            <div className='flex flex-wrap gap-4'>
              <label className='flex items-center gap-2 text-xs'>
                <Switch
                  checked={condition.invert}
                  onCheckedChange={(checked) =>
                    props.updateCondition(props.operationId, condition.id, {
                      invert: checked,
                    })
                  }
                />
                {t('Invert match')}
              </label>
              <label className='flex items-center gap-2 text-xs'>
                <Switch
                  checked={condition.pass_missing_key}
                  onCheckedChange={(checked) =>
                    props.updateCondition(props.operationId, condition.id, {
                      pass_missing_key: checked,
                    })
                  }
                />
                {t('Pass when key is missing')}
              </label>
            </div>
          </div>
        </CollapsibleContent>
      </div>
    </Collapsible>
  )
}
