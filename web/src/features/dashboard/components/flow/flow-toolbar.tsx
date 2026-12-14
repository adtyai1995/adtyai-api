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
import { Info, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { compactFlowSelectionLabel } from '@/features/dashboard/lib/flow-selection'
import type {
  FlowMetric,
  FlowNodeFilter,
  FlowNodeFilterOption,
  FlowNodeKind,
  FlowOverflowMode,
} from '@/features/dashboard/types'

import {
  FLOW_METRIC_OPTIONS,
  FLOW_OVERFLOW_MODE_OPTIONS,
  FLOW_STAGE_LABEL_KEYS,
  FLOW_TOP_LIMIT_OPTIONS,
} from './flow-chart-helpers'
import { FlowNodeFilterControl } from './flow-node-filter'

interface FlowToolbarProps {
  maskSensitive: boolean
  metric: FlowMetric
  onMetricChange: (metric: FlowMetric) => void
  topNodeLimit: number
  onTopNodeLimitChange: (limit: number) => void
  overflowMode: FlowOverflowMode
  onOverflowModeChange: (mode: FlowOverflowMode) => void
  nodeFilterStages: FlowNodeKind[]
  metricLabel: string
  formatNodeMetricValue: (value: number) => string
  nodeFilterOptions: FlowNodeFilterOption[]
  selectedNodes: FlowNodeFilter[]
  onToggleNode: (filter: FlowNodeFilter) => void
  onRemoveNode: (filter: FlowNodeFilter) => void
  onClearNodes: () => void
  isAdmin: boolean
  userFilterOptions: { label: string; value: string }[]
  selectedUsers: string[]
  onSelectedUsersChange: (users: string[]) => void
  isLoading: boolean
}

export function FlowToolbar({
  maskSensitive,
  metric,
  onMetricChange,
  topNodeLimit,
  onTopNodeLimitChange,
  overflowMode,
  onOverflowModeChange,
  nodeFilterStages,
  metricLabel,
  formatNodeMetricValue,
  nodeFilterOptions,
  selectedNodes,
  onToggleNode,
  onRemoveNode,
  onClearNodes,
  isAdmin,
  userFilterOptions,
  selectedUsers,
  onSelectedUsersChange,
  isLoading,
}: FlowToolbarProps) {
  const { t } = useTranslation()

  return (
    <div className='flex flex-col gap-2 xl:flex-row xl:items-end xl:justify-between'>
      <div className='flex min-w-0 flex-wrap items-end gap-2'>
        <div className='flex min-w-0 flex-col gap-1.5'>
          <div className='flex items-center gap-1.5'>
            <span className='text-muted-foreground text-xs font-medium'>
              {t('Flow width metric')}
            </span>
            <Tooltip>
              <TooltipTrigger
                render={
                  <button
                    type='button'
                    className='text-muted-foreground/60 hover:text-foreground flex size-5 shrink-0 items-center justify-center rounded-md'
                    aria-label={t('Flow width metric')}
                  />
                }
              >
                <Info className='size-3.5' />
              </TooltipTrigger>
              <TooltipContent className='max-w-[14rem]'>
                {t('Choose how flow widths are calculated.')}
              </TooltipContent>
            </Tooltip>
          </div>
          <Tabs
            value={metric}
            onValueChange={(value) => onMetricChange(value as FlowMetric)}
            className='shrink-0'
          >
            <TabsList aria-label={t('Flow width metric')}>
              {FLOW_METRIC_OPTIONS.map((option) => {
                const Icon = option.icon
                return (
                  <TabsTrigger
                    key={option.value}
                    value={option.value}
                    className='gap-1.5 px-2.5 text-xs'
                  >
                    <Icon data-icon='inline-start' aria-hidden='true' />
                    {t(option.labelKey)}
                  </TabsTrigger>
                )
              })}
            </TabsList>
          </Tabs>
        </div>

        <div className='flex min-w-0 flex-col gap-1.5'>
          <span className='text-muted-foreground text-xs font-medium'>
            {t('Display limit')}
          </span>
          <Tabs
            value={String(topNodeLimit)}
            onValueChange={(value) => onTopNodeLimitChange(Number(value))}
            className='shrink-0'
          >
            <TabsList aria-label={t('Display limit')}>
              {FLOW_TOP_LIMIT_OPTIONS.map((limit) => (
                <TabsTrigger
                  key={limit}
                  value={String(limit)}
                  className='px-2.5 text-xs'
                >
                  {t('Top {{count}}', { count: limit })}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
        </div>

        <div className='flex min-w-0 flex-col gap-1.5'>
          <span className='text-muted-foreground text-xs font-medium'>
            {t('Overflow items')}
          </span>
          <Tabs
            value={overflowMode}
            onValueChange={(value) =>
              onOverflowModeChange(value as FlowOverflowMode)
            }
            className='shrink-0'
          >
            <TabsList aria-label={t('Overflow items')}>
              {FLOW_OVERFLOW_MODE_OPTIONS.map((option) => (
                <TabsTrigger
                  key={option.value}
                  value={option.value}
                  className='px-2.5 text-xs'
                >
                  {t(option.labelKey)}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
        </div>

        <FlowNodeFilterControl
          maskSensitive={maskSensitive}
          stages={nodeFilterStages}
          stageLabels={FLOW_STAGE_LABEL_KEYS}
          metricLabel={metricLabel}
          formatMetricValue={formatNodeMetricValue}
          options={nodeFilterOptions}
          selectedNodes={selectedNodes}
          onToggleNode={onToggleNode}
          onRemoveNode={onRemoveNode}
          onClearNodes={onClearNodes}
        />
      </div>

      <div className='flex min-w-0 items-center gap-2 xl:justify-end'>
        {isAdmin && (
          <div className='flex min-w-0 flex-col gap-2 sm:flex-row xl:w-[min(24rem,34vw)]'>
            <MultiSelect
              options={userFilterOptions}
              selected={selectedUsers}
              onChange={onSelectedUsersChange}
              placeholder={t('All users')}
              emptyText={t('No users')}
              maxVisibleChips={2}
              renderSelectedSummary={(values) =>
                compactFlowSelectionLabel(values.length)
              }
            />
          </div>
        )}
        {isLoading && (
          <Loader2 className='text-muted-foreground size-4 animate-spin' />
        )}
      </div>
    </div>
  )
}
