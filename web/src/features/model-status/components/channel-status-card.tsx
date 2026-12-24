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
import { Activity, Clock, KeyRound, Layers } from 'lucide-react'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import {
  HEALTH_TONE,
  latencyLabel,
  channelStatusLabel,
} from '../lib/channel-labels'
import {
  formatCheckedTimestamp,
  formatGroupRatio,
  formatLatency,
  formatSuccessRate,
  getPlatformMeta,
  getSuccessRateToneClass,
  type ChannelStatusCardItem,
} from '../lib/channel-status'
import { ChannelHeartbeatBars } from './channel-heartbeat-bars'

function ChannelHealth({ item }: { item: ChannelStatusCardItem }) {
  const { t } = useTranslation()
  let source = t('Status')
  if (item.monitorMode === 'traffic') source = t('Site traffic')
  if (item.monitorMode === 'official' || item.monitorMode === 'hybrid') {
    source = t('Official status')
  }
  if (item.active) source = t('Active probe')
  return (
    <StatusBadge
      type='text'
      role='status'
      aria-label={source}
      title={source}
      variant={HEALTH_TONE[item.health]}
      label={channelStatusLabel(item.health, t)}
      showDot
      copyable={false}
      className={cn(
        'shrink-0 max-w-[55%] text-[13px] [&>span:last-child]:whitespace-normal [&>span:last-child]:text-end',
        item.health === 'degraded' &&
          'text-yellow-700 dark:text-yellow-300 [&>span:first-child]:bg-yellow-500',
        item.health === 'partial_outage' &&
          'text-orange-700 dark:text-orange-300 [&>span:first-child]:bg-orange-500'
      )}
    />
  )
}

interface ChannelStatusCardProps {
  item: ChannelStatusCardItem
  onCreateApiKey?: (groupId: string) => void
}

export const ChannelStatusCard = memo(function ChannelStatusCard(
  props: ChannelStatusCardProps
) {
  const { t } = useTranslation()
  const { item, onCreateApiKey } = props
  const { groupId } = item
  const platformMeta = getPlatformMeta(item.platform)
  const checkedAt = formatCheckedTimestamp(item.lastCheckedAt)
  const successRateTone = getSuccessRateToneClass(item.uptime)

  return (
    <Card
      role='article'
      aria-label={item.displayName}
      className='min-w-0 gap-3.5 rounded-2xl p-4 shadow-none xl:max-2xl:px-3'
    >
      {/* Top row: platform icon + title/status + tags */}
      <div className='flex items-start gap-3 xl:max-2xl:gap-2'>
        <div
          className='border-border/80 bg-muted/35 flex size-10 shrink-0 items-center justify-center rounded-xl border xl:max-2xl:size-8'
          aria-hidden='true'
        >
          {platformMeta.lobeIcon ? (
            getLobeIcon(platformMeta.lobeIcon, 20)
          ) : (
            <Layers className='text-muted-foreground size-5' />
          )}
        </div>

        <div className='min-w-0 flex-1'>
          <div className='flex items-center justify-between gap-1.5'>
            <h3
              className='text-foreground min-w-0 text-[15px] font-semibold wrap-anywhere'
              title={item.displayName}
            >
              {item.displayName}
            </h3>
            <ChannelHealth item={item} />
          </div>

          <div className='mt-1.5 flex flex-wrap items-center gap-1.5'>
            <span className='bg-info-soft text-info inline-flex max-w-full items-center rounded-md px-2 py-0.5 text-[11px] font-medium wrap-anywhere'>
              {platformMeta.id === 'other' ? t('Other') : platformMeta.labelKey}
            </span>

            {item.groupRatio !== null && (
              <span className='bg-warning-soft text-warning inline-flex items-center rounded-md px-2 py-0.5 text-[11px] font-medium tabular-nums'>
                {t('Multiplier x{{ratio}}', {
                  ratio: formatGroupRatio(item.groupRatio),
                })}
              </span>
            )}

            {item.probeModel && (
              <span
                className='bg-muted text-muted-foreground max-w-full rounded-md px-2 py-0.5 font-mono text-[11px] wrap-anywhere'
                title={item.probeModel}
              >
                {item.probeModel}
              </span>
            )}

            {item.probeType === 'image' && (
              <span className='bg-secondary text-secondary-foreground border-border/60 inline-flex items-center rounded-md border px-1.5 py-0.5 text-[11px] font-medium'>
                {t('Image')}
              </span>
            )}
          </div>
        </div>
      </div>

      <dl className='mt-auto grid grid-cols-2 gap-2'>
        <div className='border-border/70 bg-muted/25 flex min-w-0 flex-col rounded-xl border p-2.5 xl:max-2xl:px-1.5'>
          <dt className='text-muted-foreground flex-1 text-xs'>
            <Clock className='me-1 inline size-3' aria-hidden='true' />
            {latencyLabel(item.latencyKind, t)}
            <span className='mt-0.5 block text-[11px]'>{t('Last 24h')}</span>
          </dt>
          <dd className='mt-1.5 text-lg leading-6 font-bold tabular-nums'>
            {formatLatency(item.avgPingMs)}
          </dd>
        </div>
        <div className='border-border/70 bg-muted/25 flex min-w-0 flex-col rounded-xl border p-2.5 xl:max-2xl:px-1.5'>
          <dt className='text-muted-foreground flex-1 text-xs'>
            <Activity className='me-1 inline size-3' aria-hidden='true' />
            {item.active ? t('Probe success rate') : t('Success rate')}
            <span className='mt-0.5 block text-[11px]'>{t('Last 24h')}</span>
          </dt>
          <dd
            className={cn(
              'mt-1.5 text-lg leading-6 font-bold tabular-nums',
              successRateTone
            )}
          >
            {formatSuccessRate(item.uptime)}
          </dd>
        </div>
      </dl>

      <div className='border-border/80 flex flex-wrap items-center justify-between gap-1 border-t pt-3'>
        <div className='min-w-0'>
          <div className='text-muted-foreground text-[11px] leading-tight'>
            {t('Last check time')}
          </div>
          <div className='text-muted-foreground mt-0.5 text-[11px] leading-tight tabular-nums'>
            {checkedAt}
          </div>
        </div>

        {onCreateApiKey &&
          groupId &&
          groupId !== 'auto' &&
          item.groupRatio !== null && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              aria-label={t('Create API Key for {{group}}', {
                group: item.displayName,
              })}
              onClick={() => onCreateApiKey(groupId)}
              className='h-7 shrink-0 gap-1.5 rounded-full px-2.5 text-xs font-medium shadow-none xl:max-2xl:gap-1 xl:max-2xl:px-1.5'
            >
              <KeyRound className='size-3' aria-hidden='true' />
              <span>{t('Create API Key')}</span>
            </Button>
          )}
      </div>

      {/* Bottom 24-Bar Heartbeat Timeline */}
      <ChannelHeartbeatBars
        heartbeats={item.heartbeats}
        serverTime={item.serverTime}
      />
    </Card>
  )
})

export const ChannelStatusSummary = memo(function ChannelStatusSummary({
  item,
}: {
  item: ChannelStatusCardItem
}) {
  const { t } = useTranslation()
  const { lobeIcon } = getPlatformMeta(item.platform)

  return (
    <Card
      data-card-hover='false'
      className='border-border/60 min-w-0 gap-2 rounded-none border-b px-4 py-3 shadow-none ring-0 last:border-b-0'
    >
      <div className='flex min-w-0 items-center gap-1.5'>
        <span className='inline-flex shrink-0 items-center' aria-hidden='true'>
          {lobeIcon ? (
            getLobeIcon(lobeIcon, 18)
          ) : (
            <Layers className='text-muted-foreground size-4.5' />
          )}
        </span>
        <h4
          className='min-w-0 font-semibold wrap-anywhere'
          title={item.displayName}
        >
          {item.displayName}
        </h4>
        <span
          className='bg-muted text-foreground shrink-0 rounded-md px-1.5 py-0.5 text-xs font-medium tabular-nums'
          title={t('Multiplier')}
        >
          {item.groupRatio === null
            ? '—'
            : `${formatGroupRatio(item.groupRatio)}×`}
        </span>
      </div>
      <dl className='text-muted-foreground grid min-w-0 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-1 text-[13px]'>
        <dt>{t('Monitored model')}</dt>
        <dd
          className='text-foreground text-end font-mono text-xs wrap-anywhere'
          title={item.probeModel || undefined}
        >
          {item.probeModel || '—'}
        </dd>
        <dt>{t('Status')}</dt>
        <dd className='flex min-w-0 justify-end'>
          <ChannelHealth item={item} />
        </dd>
        <dt>{item.active ? t('Probe success rate') : t('Success rate')}</dt>
        <dd className='text-foreground text-end text-sm font-semibold tabular-nums'>
          {formatSuccessRate(item.uptime)}
        </dd>
      </dl>
    </Card>
  )
})
