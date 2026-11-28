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
import { GripVertical, Plus, Search } from 'lucide-react'
import {
  type DragEvent,
  type KeyboardEvent,
  useCallback,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ScrollArea } from '@/components/ui/scroll-area'
import { cn } from '@/lib/utils'

import { getModeTagTailwind } from './param-override-draft-utils'
import {
  OPERATION_MODE_LABEL_MAP,
  type ParamOverrideOperation,
} from './param-override-presets'
import { getOperationSummary } from './param-override-utils'

type ParamOverrideRulesSidebarProps = {
  operations: ParamOverrideOperation[]
  filteredOperations: ParamOverrideOperation[]
  operationCount: number
  topOperationModes: [string, number][]
  operationSearch: string
  selectedOperationId: string
  onOperationSearchChange: (value: string) => void
  onSelectOperation: (operationId: string) => void
  onAddOperation: () => void
  onReorderOperations: (
    sourceId: string,
    targetId: string,
    position: 'before' | 'after'
  ) => void
}

export function ParamOverrideRulesSidebar(
  props: ParamOverrideRulesSidebarProps
) {
  const { t } = useTranslation()

  const [draggedOperationId, setDraggedOperationId] = useState('')
  const [dragOverOperationId, setDragOverOperationId] = useState('')
  const [dragOverPosition, setDragOverPosition] = useState<'before' | 'after'>(
    'before'
  )

  const resetDragState = useCallback(() => {
    setDraggedOperationId('')
    setDragOverOperationId('')
    setDragOverPosition('before')
  }, [])

  const onSelectOperation = props.onSelectOperation
  const onReorderOperations = props.onReorderOperations

  const handleDragStart = useCallback(
    (event: DragEvent, operationId: string) => {
      setDraggedOperationId(operationId)
      onSelectOperation(operationId)
      event.dataTransfer.effectAllowed = 'move'
      event.dataTransfer.setData('text/plain', operationId)
    },
    [onSelectOperation]
  )

  const handleDragOver = useCallback(
    (event: DragEvent, operationId: string) => {
      event.preventDefault()
      if (!draggedOperationId || draggedOperationId === operationId) return
      const rect = event.currentTarget.getBoundingClientRect()
      const position: 'before' | 'after' =
        event.clientY - rect.top > rect.height / 2 ? 'after' : 'before'
      setDragOverOperationId(operationId)
      setDragOverPosition(position)
      event.dataTransfer.dropEffect = 'move'
    },
    [draggedOperationId]
  )

  const handleDrop = useCallback(
    (event: DragEvent, operationId: string) => {
      event.preventDefault()
      const sourceId =
        draggedOperationId || event.dataTransfer.getData('text/plain')
      const position =
        dragOverOperationId === operationId ? dragOverPosition : 'before'
      if (sourceId && operationId && sourceId !== operationId) {
        onReorderOperations(sourceId, operationId, position)
      }
      resetDragState()
    },
    [
      draggedOperationId,
      dragOverOperationId,
      dragOverPosition,
      onReorderOperations,
      resetDragState,
    ]
  )

  return (
    <div className='flex w-[280px] flex-shrink-0 flex-col border-r'>
      <div className='flex items-center justify-between border-b px-3 py-2'>
        <div className='flex items-center gap-2'>
          <span className='text-sm font-medium'>{t('Rules')}</span>
          <Badge variant='secondary'>
            {props.operationCount}/{props.operations.length}
          </Badge>
        </div>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={props.onAddOperation}
        >
          <Plus className='h-4 w-4' />
        </Button>
      </div>

      {props.topOperationModes.length > 0 && (
        <div className='flex flex-wrap gap-1 border-b px-3 py-2'>
          {props.topOperationModes.map(([mode, count]) => (
            <span
              key={`mode_stat_${mode}`}
              className={cn(
                'inline-flex items-center rounded-md border px-1.5 py-0.5 text-[10px] font-medium',
                getModeTagTailwind(mode)
              )}
            >
              {t(OPERATION_MODE_LABEL_MAP[mode] || mode)} · {count}
            </span>
          ))}
        </div>
      )}

      <div className='px-3 py-2'>
        <div className='relative'>
          <Search className='text-muted-foreground absolute top-2.5 left-2.5 h-3.5 w-3.5' />
          <Input
            value={props.operationSearch}
            onChange={(e) => props.onOperationSearchChange(e.target.value)}
            placeholder={t('Search rules...')}
            className='h-8 pl-8 text-xs'
          />
        </div>
      </div>

      <ScrollArea className='flex-1'>
        <div className='flex flex-col gap-1 px-3 pb-3'>
          {props.filteredOperations.length === 0 ? (
            <p className='text-muted-foreground py-4 text-center text-xs'>
              {t('No matching rules')}
            </p>
          ) : (
            props.filteredOperations.map((operation) => {
              const index = props.operations.findIndex(
                (o) => o.id === operation.id
              )
              const isActive = operation.id === props.selectedOperationId
              const isDragging = operation.id === draggedOperationId
              const isDropTarget =
                operation.id === dragOverOperationId &&
                draggedOperationId !== '' &&
                draggedOperationId !== operation.id

              return (
                <div
                  key={operation.id}
                  role='button'
                  tabIndex={0}
                  draggable={props.operations.length > 1}
                  onClick={() => props.onSelectOperation(operation.id)}
                  onDragStart={(e) => handleDragStart(e, operation.id)}
                  onDragOver={(e) => handleDragOver(e, operation.id)}
                  onDrop={(e) => handleDrop(e, operation.id)}
                  onDragEnd={resetDragState}
                  onKeyDown={(e: KeyboardEvent) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      props.onSelectOperation(operation.id)
                    }
                  }}
                  className={cn(
                    'cursor-pointer rounded-lg border p-2.5 transition-colors',
                    isActive
                      ? 'border-primary bg-primary/5'
                      : 'hover:bg-muted/50',
                    isDragging && 'opacity-50',
                    isDropTarget &&
                      dragOverPosition === 'before' &&
                      'border-t-primary border-t-2',
                    isDropTarget &&
                      dragOverPosition === 'after' &&
                      'border-b-primary border-b-2'
                  )}
                >
                  <div className='flex items-start gap-2'>
                    <GripVertical
                      className={cn(
                        'text-muted-foreground mt-0.5 h-3.5 w-3.5 flex-shrink-0',
                        props.operations.length > 1
                          ? 'cursor-grab'
                          : 'cursor-default'
                      )}
                    />
                    <div className='min-w-0 flex-1'>
                      <div className='flex items-center justify-between gap-1'>
                        <span className='text-xs font-semibold'>
                          #{index + 1}
                        </span>
                        <Badge variant='outline' className='text-[10px]'>
                          {operation.conditions.length}
                        </Badge>
                      </div>
                      <p className='text-muted-foreground mt-0.5 line-clamp-1 text-[11px]'>
                        {getOperationSummary(operation, index)}
                      </p>
                      {operation.description.trim() && (
                        <p className='text-muted-foreground mt-0.5 line-clamp-2 text-[10px]'>
                          {operation.description}
                        </p>
                      )}
                      <span
                        className={cn(
                          'mt-1 inline-flex items-center rounded-md border px-1.5 py-0.5 text-[10px] font-medium',
                          getModeTagTailwind(operation.mode || 'set')
                        )}
                      >
                        {t(
                          OPERATION_MODE_LABEL_MAP[operation.mode || 'set'] ||
                            operation.mode ||
                            'set'
                        )}
                      </span>
                    </div>
                  </div>
                </div>
              )
            })
          )}
        </div>
      </ScrollArea>
    </div>
  )
}
