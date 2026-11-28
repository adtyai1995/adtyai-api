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
import { ChevronRight, EyeOff, GitBranch, Info } from 'lucide-react'
import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'

import { IconBadge } from '@/components/ui/icon-badge'
import { Toggle } from '@/components/ui/toggle'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import type { FlowNodeKind } from '@/features/dashboard/types'
import { cn } from '@/lib/utils'

import { FLOW_STAGE_META } from './flow-chart-helpers'

interface FlowStageTogglesProps {
  chartTitle: string
  stages: FlowNodeKind[]
  hiddenStages: FlowNodeKind[]
  onToggleStage: (stage: FlowNodeKind) => void
}

export function FlowStageToggles({
  chartTitle,
  stages,
  hiddenStages,
  onToggleStage,
}: FlowStageTogglesProps) {
  const { t } = useTranslation()

  return (
    <div className='flex w-full flex-col gap-2 border-b px-3 py-2 sm:px-5 sm:py-3 lg:flex-row lg:items-center lg:justify-between'>
      <div className='flex min-w-0 items-center gap-2'>
        <IconBadge tone='info' size='sm'>
          <GitBranch />
        </IconBadge>
        <div className='text-[15px] font-semibold tracking-tight'>
          {chartTitle}
        </div>
      </div>
      <div className='flex min-w-0 items-center gap-1 overflow-x-auto pb-1 lg:justify-end lg:pb-0'>
        <Tooltip>
          <TooltipTrigger
            render={
              <button
                type='button'
                className='text-muted-foreground/60 hover:text-foreground flex size-6 shrink-0 items-center justify-center rounded-md'
                aria-label={t('Show or hide flow columns')}
              />
            }
          >
            <Info className='size-3.5' />
          </TooltipTrigger>
          <TooltipContent className='max-w-[16rem]'>
            {t('Click a stage to show or hide that column')}
          </TooltipContent>
        </Tooltip>
        {stages.map((stage, index) => {
          const meta = FLOW_STAGE_META[stage]
          const visible = !hiddenStages.includes(stage)
          return (
            <Fragment key={stage}>
              {index > 0 && (
                <ChevronRight className='text-muted-foreground/40 size-3.5 shrink-0' />
              )}
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Toggle
                      variant='outline'
                      size='sm'
                      pressed={visible}
                      onPressedChange={() => onToggleStage(stage)}
                      aria-label={t(meta.labelKey)}
                      className={cn('shrink-0', !visible && 'opacity-50')}
                    />
                  }
                >
                  {!visible && <EyeOff className='size-3' />}
                  {t(meta.labelKey)}
                </TooltipTrigger>
                <TooltipContent>{t(meta.descKey)}</TooltipContent>
              </Tooltip>
            </Fragment>
          )
        })}
      </div>
    </div>
  )
}
