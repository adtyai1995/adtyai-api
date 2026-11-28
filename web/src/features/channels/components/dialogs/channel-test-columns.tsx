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
import type { ColumnDef } from '@tanstack/react-table'
import type { TFunction } from 'i18next'
import { Gauge, Loader2 } from 'lucide-react'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import type {
  FailureDetailsState,
  ModelRow,
  TestResult,
} from './channel-test-helpers'
import { TestResultCell, TestStatusCell } from './channel-test-subcomponents'

export function buildTestModelColumns({
  defaultTestModel,
  isBatchTesting,
  t,
  testResults,
  testingModels,
  onOpenDetails,
  onTestSingleModel,
}: {
  defaultTestModel?: string
  isBatchTesting: boolean
  t: TFunction
  testResults: Record<string, TestResult>
  testingModels: Set<string>
  onOpenDetails: (details: FailureDetailsState) => void
  onTestSingleModel: (model: string) => void
}): ColumnDef<ModelRow>[] {
  return [
    {
      id: 'select',
      header: ({ table }) => (
        <Checkbox
          checked={table.getIsAllRowsSelected()}
          indeterminate={
            table.getIsSomeRowsSelected() && !table.getIsAllRowsSelected()
          }
          onCheckedChange={(value) => table.toggleAllRowsSelected(!!value)}
          aria-label={t('Select all models')}
        />
      ),
      cell: ({ row }) => (
        <Checkbox
          checked={row.getIsSelected()}
          onCheckedChange={(value) => row.toggleSelected(!!value)}
          aria-label={t('Select model {{model}}', {
            model: row.original.model,
          })}
        />
      ),
      enableSorting: false,
      enableHiding: false,
      size: 40,
    },
    {
      accessorKey: 'model',
      header: t('Model'),
      cell: ({ row }) => {
        const model = row.original.model
        const isDefault = defaultTestModel === model

        return (
          <div className='flex w-max items-center gap-2 whitespace-nowrap'>
            <span className='font-medium whitespace-nowrap' title={model}>
              {model}
            </span>
            {isDefault && (
              <StatusBadge
                label={t('Default')}
                variant='info'
                size='sm'
                copyable={false}
              />
            )}
          </div>
        )
      },
    },
    {
      id: 'status',
      header: t('Status'),
      cell: ({ row }) => (
        <TestStatusCell result={testResults[row.original.model]} />
      ),
      enableSorting: false,
      size: 112,
    },
    {
      id: 'result',
      header: t('Result'),
      cell: ({ row }) => {
        const model = row.original.model
        return (
          <TestResultCell
            result={testResults[model]}
            model={model}
            onOpenDetails={onOpenDetails}
          />
        )
      },
      enableSorting: false,
      size: 320,
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: ({ row }) => {
        const model = row.original.model
        const isTestingModel = testingModels.has(model)

        return (
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  variant='ghost'
                  size='icon-sm'
                  onClick={() => onTestSingleModel(model)}
                  disabled={isTestingModel || isBatchTesting}
                  aria-label={t('Test Connection')}
                />
              }
            >
              {isTestingModel ? (
                <Loader2 className='size-4 animate-spin' />
              ) : (
                <Gauge className='size-4' />
              )}
            </TooltipTrigger>
            <TooltipContent>{t('Test Connection')}</TooltipContent>
          </Tooltip>
        )
      },
      enableSorting: false,
    },
  ]
}
