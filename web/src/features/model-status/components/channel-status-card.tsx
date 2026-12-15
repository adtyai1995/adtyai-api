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
import { KeyRound, Layers } from 'lucide-react'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import { HEALTH_TONE, officialStatusLabel } from '../lib/channel-labels'
import {
  formatGroupRatio,
  formatSuccessRate,
  getPlatformMeta,
  type ChannelStatusCardItem,
} from '../lib/channel-status'

interface ChannelStatusCardProps {
  item: ChannelStatusCardItem
  compact?: boolean
  onCreateApiKey?: (groupId: string) => void
}

export const ChannelStatusCard = memo(function ChannelStatusCard(
  props: ChannelStatusCardProps
) {
  const { t } = useTranslation()
  const { item, compact, onCreateApiKey } = props
  const groupId = item.groupId
  const { lobeIcon } = getPlatformMeta(item.platform)
  const Heading = compact ? 'h4' : 'h3'
  const createLabel = t('Create API Key for {{group}}', {
    group: item.displayName,
  })

  return (
    <Card
      data-card-hover={compact ? 'false' : undefined}
      className={cn(
        'min-w-0 gap-3 p-4 shadow-none xl:max-2xl:px-3',
        compact &&
          'border-border/60 gap-2 rounded-none border-b px-4 py-3 ring-0 last:border-b-0'
      )}
    >
      <div className='flex min-w-0 items-center gap-1.5'>
        <span className='inline-flex shrink-0 items-center' aria-hidden='true'>
          {lobeIcon ? (
            getLobeIcon(lobeIcon, 18)
          ) : (
            <Layers className='text-muted-foreground size-4.5' />
          )}
        </span>
        <Heading
          className='min-w-0 font-semibold tracking-tight wrap-anywhere'
          title={item.displayName}
        >
          {item.displayName}
        </Heading>
        <span
          className='bg-muted text-foreground shrink-0 rounded-md px-1.5 py-0.5 text-xs font-medium tabular-nums'
          title={t('Multiplier')}
        >
          {item.groupRatio === null
            ? '—'
            : `${formatGroupRatio(item.groupRatio)}×`}
        </span>
        {onCreateApiKey &&
          groupId &&
          groupId !== 'auto' &&
          item.groupRatio !== null && (
            <Button
              variant='ghost'
              size='icon'
              type='button'
              className='text-muted-foreground hover:text-foreground -my-1 ms-auto -me-1.5 size-7 shrink-0'
              onClick={() => onCreateApiKey(groupId)}
              aria-label={createLabel}
              title={createLabel}
            >
              <KeyRound className='size-4' aria-hidden='true' />
            </Button>
          )}
      </div>
      <dl
        className={cn(
          'text-muted-foreground grid min-w-0 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-2 text-[13px]',
          compact && 'gap-y-1'
        )}
      >
        <dt>{t('Monitored model')}</dt>
        <dd
          className='text-foreground text-end font-mono text-xs wrap-anywhere'
          title={item.probeModel || undefined}
        >
          {item.probeModel || '—'}
        </dd>
        <dt>{t('Status')}</dt>
        <dd className='flex min-w-0 justify-end'>
          <StatusBadge
            type='text'
            role='status'
            aria-label={t('Official status')}
            variant={HEALTH_TONE[item.officialStatus]}
            label={officialStatusLabel(item.officialStatus, t)}
            showDot
            copyable={false}
            className={cn(
              'text-[13px] [&>span:last-child]:whitespace-normal [&>span:last-child]:text-end',
              item.officialStatus === 'degraded' &&
                'text-yellow-700 dark:text-yellow-300 [&>span:first-child]:bg-yellow-500',
              item.officialStatus === 'partial_outage' &&
                'text-orange-700 dark:text-orange-300 [&>span:first-child]:bg-orange-500'
            )}
          />
        </dd>
        <dt>{t('Success rate')}</dt>
        <dd
          className={cn(
            'text-end text-sm font-semibold tabular-nums',
            item.uptime !== null && 'text-foreground'
          )}
        >
          {formatSuccessRate(item.uptime)}
        </dd>
      </dl>
    </Card>
  )
})
