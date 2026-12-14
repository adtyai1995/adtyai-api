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

import { StatusBadge } from '@/components/status-badge'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import type { ModelProbeHealth } from '../api'
import {
  HEALTH_TONE,
  healthLabel,
  monitorDataNote,
  sourceLabel,
  trafficDataNote,
} from '../lib/channel-labels'
import {
  formatSuccessRate,
  type ChannelStatusCardItem,
} from '../lib/channel-status'

function ChannelHealthBadge(props: {
  health: ModelProbeHealth
  legacy?: boolean
  officialFallback?: boolean
}) {
  const { t } = useTranslation()
  if (props.health === 'unknown') {
    return (
      <span
        className='text-muted-foreground text-xs'
        title={t('No data')}
        aria-label={t('No data')}
      >
        —
      </span>
    )
  }
  const label =
    props.legacy && props.health === 'major_outage'
      ? t('Abnormal')
      : healthLabel(props.health, t)
  return (
    <StatusBadge
      type='text'
      variant={
        props.officialFallback && props.health === 'operational'
          ? 'neutral'
          : HEALTH_TONE[props.health]
      }
      label={label}
      title={undefined}
      copyable={false}
      showDot
      className='shrink-0 text-xs'
    />
  )
}

export function ChannelLiveStatus(props: { item: ChannelStatusCardItem }) {
  const { t } = useTranslation()
  const { item } = props
  let hint: string
  if (item.health === 'stale') {
    hint = t(
      'This reading has expired. Refresh reloads the latest collected reading; official sources update on their configured schedule.'
    )
  } else if (item.officialFallback) {
    hint = t(
      'No current site reading. The provider status alone cannot confirm this route is working.'
    )
  } else if (item.monitorMode === 'official') {
    hint = t(
      'The latest status reported by the provider. Site requests are excluded.'
    )
  } else if (item.monitorMode === 'active') {
    hint = t(
      'The latest valid check of the primary model. The bars summarize checks by hour.'
    )
  } else {
    hint = t(
      'The last 10 minutes of site requests determine current status. Consecutive failures and successes trigger incidents and recovery.'
    )
  }
  return (
    <Tooltip>
      <TooltipTrigger
        delay={0}
        render={
          <span role='status' tabIndex={0} aria-label={t('Current status')} />
        }
        className='focus-visible:ring-ring inline-flex cursor-help items-center gap-1.5 rounded-sm text-xs focus-visible:ring-2'
      >
        <span className='text-muted-foreground decoration-muted-foreground/50 underline decoration-dotted underline-offset-4'>
          {item.officialFallback ? t('Official fallback') : t('Current status')}
        </span>
        <ChannelHealthBadge
          health={item.health}
          legacy={item.legacy}
          officialFallback={item.officialFallback}
        />
      </TooltipTrigger>
      <TooltipContent>{hint}</TooltipContent>
    </Tooltip>
  )
}

export function ChannelSources(props: { item: ChannelStatusCardItem }) {
  const { t } = useTranslation()
  const { item } = props
  const hybrid = item.monitorMode === 'hybrid'
  const isOfficial = item.monitorMode === 'official'
  const traffic = sourceLabel('traffic', t, item.trafficScope)
  const noSamples = item.uptime === null && item.avgPingMs === null
  let sampleNote = ''
  const officialNote = monitorDataNote('official', item.officialDataStatus, t)
  if (item.activeExpired && item.activeDataStatus === 'available') {
    sampleNote = t('24h probe metrics expired')
  } else if (item.monitorMode === 'active' && item.activeDataStatus) {
    sampleNote = monitorDataNote('active', item.activeDataStatus, t)
  } else if (item.trafficExpired) {
    sampleNote = t('24h traffic data expired')
  } else if (item.trafficDataStatus && item.trafficDataStatus !== 'available') {
    sampleNote = trafficDataNote(item.trafficDataStatus, t)
  } else if (noSamples && !item.trafficDataStatus && item.health !== 'stale') {
    sampleNote =
      item.monitorMode === 'active'
        ? t('No samples')
        : t('Insufficient 24h samples')
  } else if (
    item.monitorMode !== 'active' &&
    item.health !== 'stale' &&
    item.trafficStatus === 'unknown'
  ) {
    sampleNote = t('No current reading')
  }
  let source = sourceLabel(
    item.monitorMode === 'active' ? 'active' : 'traffic',
    t,
    item.trafficScope
  )
  if (hybrid) {
    if (item.officialFallback) source = t('Based on official status')
    else if (
      item.statusReason === 'traffic' &&
      item.health !== 'stale' &&
      item.health !== 'unknown'
    ) {
      source = t('Based on site traffic')
    } else source = ''
  }

  return (
    <div className='text-muted-foreground flex min-w-0 flex-col gap-1 text-xs'>
      {!isOfficial && source && (
        <div className='flex flex-wrap items-center justify-between gap-x-2 gap-y-1'>
          <span>{source}</span>
          {!hybrid && sampleNote && <span>{sampleNote}</span>}
        </div>
      )}
      {(isOfficial || hybrid) && (
        <div className='flex flex-wrap items-center gap-x-1.5 gap-y-1'>
          <span>{t('Official')}</span>
          {item.officialName && (
            <span className='min-w-0 truncate' title={item.officialName}>
              {item.officialName}
            </span>
          )}
          {hybrid &&
            !item.officialFallback &&
            item.health !== 'stale' &&
            item.officialStatus !== 'unknown' && (
              <ChannelHealthBadge health={item.officialStatus} />
            )}
          {item.officialStatus === 'unknown' && (
            <span>{officialNote || t('No data')}</span>
          )}
          {hybrid && item.officialUptime !== null && (
            <>
              <span
                className='font-mono tabular-nums'
                title={t('Official uptime')}
              >
                {formatSuccessRate(item.officialUptime)}
              </span>
              {item.officialPeriod && (
                <span className='wrap-anywhere'>{item.officialPeriod}</span>
              )}
            </>
          )}
        </div>
      )}
      {hybrid && (
        <div className='flex flex-wrap items-center gap-x-1.5 gap-y-1'>
          <span>{traffic}</span>
          {item.statusReason !== 'traffic' &&
            item.trafficStatus !== 'unknown' &&
            !(item.trafficExpired && item.trafficStatus === 'stale') && (
              <ChannelHealthBadge health={item.trafficStatus} />
            )}
          {sampleNote && <span>{sampleNote}</span>}
        </div>
      )}
    </div>
  )
}
