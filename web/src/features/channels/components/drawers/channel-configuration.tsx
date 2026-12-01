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
import { Check, CircleAlert, CircleDashed } from 'lucide-react'
import { type ReactNode, useEffect, useState } from 'react'
import { type Control, useFormState, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import {
  CONFIGURATION_BLOCK_WATCH_FIELDS,
  CONFIGURATION_BLOCKS,
  getChannelConfigurationBlockStatus,
  getChannelConfigurationState,
  type ChannelConfigurationBlock,
  type ChannelConfigurationSection,
  type ChannelConfigurationStatus,
} from '../../lib/channel-configuration'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  type ChannelFormValues,
} from '../../lib/channel-form'

type ChannelConfigurationBadges = Partial<
  Record<ChannelConfigurationSection, { count: number; label: string }>
>

type ChannelConfigurationProps = {
  section: ChannelConfigurationSection
  onSectionChange: (section: ChannelConfigurationSection) => void
  statuses?: Record<ChannelConfigurationSection, ChannelConfigurationStatus>
  control?: Control<ChannelFormValues>
  isEditing?: boolean
  /** Item counts shown on a tab; a count replaces the plain configured mark. */
  badges?: ChannelConfigurationBadges
  connection: ReactNode
  models: ReactNode
  quickOptions: ReactNode
  routing: ReactNode
  request: ReactNode
  other: ReactNode
}

function ChannelConfigurationTabsBar(props: {
  statuses: Record<ChannelConfigurationSection, ChannelConfigurationStatus>
  badges?: ChannelConfigurationBadges
}) {
  const { t } = useTranslation()
  const sections = [
    { id: 'connection', label: t('Connection & Models') },
    { id: 'routing', label: t('Routing & Mapping') },
    { id: 'request', label: t('Request & Response') },
    { id: 'other', label: t('Other Settings') },
  ] as const

  return (
    <div className='-mt-1 shrink-0 overflow-x-auto py-1'>
      <TabsList
        aria-label={t('Channel configuration')}
        variant='line'
        className='min-w-full justify-start'
      >
        {sections.map((section) => {
          const status = props.statuses[section.id]
          const badge = props.badges?.[section.id]
          const showBadge = Boolean(badge && badge.count > 0)
          return (
            <TabsTrigger
              key={section.id}
              value={section.id}
              className='gap-2 px-3'
            >
              {section.label}
              {showBadge && badge && (
                <Badge
                  variant='secondary'
                  aria-label={badge.label}
                  className='h-4 min-w-4 px-1 text-[10px] tabular-nums'
                >
                  {badge.count}
                </Badge>
              )}
              {!(showBadge && status === 'configured') && (
                <ChannelConfigurationStatusIndicator
                  status={status}
                  required={section.id === 'connection'}
                />
              )}
            </TabsTrigger>
          )
        })}
      </TabsList>
    </div>
  )
}

function WatchedChannelConfigurationTabsBar(props: {
  control: Control<ChannelFormValues>
  isEditing: boolean
  badges?: ChannelConfigurationBadges
}) {
  const watchedValues = useWatch({ control: props.control })
  const { errors } = useFormState({ control: props.control })
  const mergedValues: ChannelFormValues = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    ...watchedValues,
  } as ChannelFormValues
  const { sections } = getChannelConfigurationState(
    mergedValues,
    errors,
    props.isEditing
  )
  return (
    <ChannelConfigurationTabsBar statuses={sections} badges={props.badges} />
  )
}

export function ChannelConfigurationBlockCard(props: {
  block: ChannelConfigurationBlock
  control: Control<ChannelFormValues>
  ariaLabel: string
  className?: string
  children: ReactNode | ((status: ChannelConfigurationStatus) => ReactNode)
}) {
  const watchFields = CONFIGURATION_BLOCK_WATCH_FIELDS[props.block]
  const watchedTuple = useWatch({
    control: props.control,
    name: watchFields,
  })
  const { errors } = useFormState({
    control: props.control,
    name: CONFIGURATION_BLOCKS[props.block].fields,
  })
  const partialValues: Record<string, unknown> = {}
  watchFields.forEach((field, index) => {
    partialValues[field] = watchedTuple[index]
  })
  const status = getChannelConfigurationBlockStatus(
    props.block,
    partialValues as Partial<ChannelFormValues>,
    errors
  )
  return (
    <div
      role='group'
      aria-label={props.ariaLabel}
      className={cn(
        'border-border/60 rounded-lg border p-4 transition-colors',
        status === 'configured' && 'border-primary/35 ring-primary/20 ring-1',
        status === 'error' &&
          'border-destructive/50 ring-destructive/20 ring-1',
        props.className
      )}
    >
      {typeof props.children === 'function'
        ? props.children(status)
        : props.children}
    </div>
  )
}

export function ChannelConfigurationStatusIndicator(props: {
  status: ChannelConfigurationStatus
  required?: boolean
}) {
  const { t } = useTranslation()
  if (props.status === 'idle' && !props.required) return null
  let label = t('Incomplete')
  let StatusIcon = CircleDashed
  let iconColor = 'text-warning'
  if (props.status === 'error') {
    label = t('Error')
    StatusIcon = CircleAlert
    iconColor = 'text-destructive'
  }
  if (props.status === 'ready') {
    label = t('Ready')
    StatusIcon = Check
    iconColor = 'text-success'
  }
  if (props.status === 'configured') {
    label = t('Configured')
    StatusIcon = Check
    iconColor = 'text-success'
  }
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            role='img'
            aria-label={label}
            className={cn('inline-flex shrink-0 items-center', iconColor)}
          />
        }
      >
        <StatusIcon className='size-3.5' aria-hidden='true' />
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

export function ChannelConfiguration(props: ChannelConfigurationProps) {
  const [visited, setVisited] = useState(() => new Set([props.section]))
  useEffect(() => {
    setVisited((previous) => {
      if (previous.has(props.section)) return previous
      return new Set([...previous, props.section])
    })
  }, [props.section])

  return (
    <Tabs
      value={props.section}
      onValueChange={(value) =>
        props.onSectionChange(value as ChannelConfigurationSection)
      }
      className='min-h-0 flex-1 gap-5'
    >
      {props.control ? (
        <WatchedChannelConfigurationTabsBar
          control={props.control}
          isEditing={Boolean(props.isEditing)}
          badges={props.badges}
        />
      ) : (
        <ChannelConfigurationTabsBar
          statuses={
            props.statuses ?? {
              connection: 'idle',
              routing: 'idle',
              request: 'idle',
              other: 'idle',
            }
          }
          badges={props.badges}
        />
      )}
      <TabsContent
        value='connection'
        keepMounted
        className='-m-1 min-h-0 overflow-y-auto overscroll-contain p-1'
      >
        <div className='grid min-w-0 items-start gap-6 lg:grid-cols-2'>
          <div className='flex min-w-0 flex-col gap-5'>{props.connection}</div>
          <div className='flex min-w-0 flex-col gap-5'>
            {props.models}
            {props.quickOptions}
          </div>
        </div>
      </TabsContent>
      <TabsContent
        value='routing'
        keepMounted
        className='-m-1 min-h-0 space-y-5 overflow-y-auto overscroll-contain p-1'
      >
        {(props.section === 'routing' || visited.has('routing')) &&
          props.routing}
      </TabsContent>
      <TabsContent
        value='request'
        keepMounted
        className='-m-1 min-h-0 space-y-5 overflow-y-auto overscroll-contain p-1'
      >
        {(props.section === 'request' || visited.has('request')) &&
          props.request}
      </TabsContent>
      <TabsContent
        value='other'
        keepMounted
        className='-m-1 min-h-0 space-y-5 overflow-y-auto overscroll-contain p-1'
      >
        {(props.section === 'other' || visited.has('other')) && props.other}
      </TabsContent>
    </Tabs>
  )
}
