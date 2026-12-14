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
import { Activity, RotateCw } from 'lucide-react'
import { memo, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { ScrollArea } from '@/components/ui/scroll-area'
import { ChannelHeartbeatBars } from '@/features/model-status/components/channel-heartbeat-bars'
import {
  ChannelLiveStatus,
  ChannelSources,
} from '@/features/model-status/components/channel-sources'
import { useModelProbeStatus } from '@/features/model-status/hooks/use-model-probe-status'
import { latencyLabel } from '@/features/model-status/lib/channel-labels'
import {
  hasGroupSnapshot,
  type ChannelReading,
} from '@/features/model-status/lib/channel-monitoring'
import {
  formatLatency,
  formatSuccessRate,
  getPlatformMeta,
  resolveChannelCard,
  type ChannelStatusCardItem,
} from '@/features/model-status/lib/channel-status'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { PanelWrapper } from '../ui/panel-wrapper'

// Only pre-group responses use model or monitor rows. Never combine their
// samples or averages with a group snapshot, even if its metrics are null.
function overviewRows(
  group: ChannelReading,
  index: number,
  name: (id: string) => string
) {
  if (!hasGroupSnapshot(group)) {
    const rows = group.models?.length ? group.models : group.monitors
    if (rows?.length) {
      return rows.map((row) => {
        const probeModel = 'model' in row ? row.model : row.name
        return resolveChannelCard(
          {
            categoryName: group.categoryName,
            groupId: group.groupId,
            platform: group.platform,
            probeModel,
            probeType: group.probeType,
            status: row.status,
            uptime: row.uptime,
            heartbeats: row.heartbeats,
            avgPingMs: 'avgPingMs' in row ? row.avgPingMs : undefined,
            lastCheckedAt:
              'lastCheckedAt' in row ? row.lastCheckedAt : undefined,
          },
          index,
          name
        )
      })
    }
  }
  return [resolveChannelCard(group, index, name)]
}

const UptimeRow = memo(function UptimeRow(props: {
  item: ChannelStatusCardItem
}) {
  const { t } = useTranslation()
  const { item } = props
  const official = item.monitorMode === 'official'
  const platform = getPlatformMeta(item.platform)
  const latency = item.avgPingMs
  let duration = formatLatency(latency)
  if (latency !== null && latency < 1000) {
    duration = `${Math.round(latency)} ${t('ms')}`
  }
  return (
    <div className='hover:bg-muted/40 border-border/60 min-w-0 border-b transition-colors'>
      <div className='bg-canvas flex flex-wrap items-center justify-between gap-2 border-b px-3 py-2 sm:px-5'>
        <h4
          className='min-w-0 truncate text-xs font-semibold'
          title={item.displayName}
        >
          {item.displayName}
        </h4>
        <ChannelLiveStatus item={item} />
      </div>
      <div className='space-y-2 px-3 py-2 sm:px-5 sm:py-2.5'>
        <div className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1'>
          <div className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
            {platform.id !== 'other' && (
              <span className='text-muted-foreground truncate'>
                {platform.labelKey}
              </span>
            )}
            {item.probeModel && (
              <span className='truncate font-mono' title={item.probeModel}>
                {item.probeModel}
              </span>
            )}
          </div>
          <ChannelSources item={item} />
        </div>
        <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs'>
          {official ? (
            <span className='wrap-anywhere'>
              {t('Official uptime')} {item.officialPeriod}
            </span>
          ) : (
            <div className='flex flex-wrap items-center gap-1.5'>
              <span>
                {t('Last 24h')} ·{' '}
                <span>{latencyLabel(item.latencyKind, t)}</span>
              </span>
              <span className='text-foreground font-mono tabular-nums'>
                {duration}
              </span>
            </div>
          )}
          <div className='flex items-center gap-1.5'>
            {!official && <span>{t('Success rate')}</span>}
            <span className='text-foreground font-mono text-sm font-semibold tabular-nums'>
              {formatSuccessRate(official ? item.officialUptime : item.uptime)}
            </span>
          </div>
        </div>
        <ChannelHeartbeatBars item={item} compact />
      </div>
    </div>
  )
})

export function UptimePanel() {
  const { t } = useTranslation()
  const groupDisplay = useGroupDisplay()

  const uptimeQuery = useModelProbeStatus({ refetchInterval: 60_000 })
  const rows = useMemo(
    () =>
      [...uptimeQuery.groups]
        .sort((a, b) => groupDisplay.compare(a.groupId ?? '', b.groupId ?? ''))
        .flatMap((group, index) =>
          overviewRows(group, index, groupDisplay.name)
        ),
    [uptimeQuery.groups, groupDisplay]
  )
  const errorMessage = uptimeQuery.isError
    ? getServerErrorMessage(
        uptimeQuery.error,
        t('Failed to load uptime status')
      )
    : null

  const handleRefresh = () => {
    void uptimeQuery.refetch()
  }

  return (
    <PanelWrapper
      title={
        <span className='flex items-center gap-2'>
          <IconBadge tone='neutral' size='sm'>
            <Activity />
          </IconBadge>
          {t('Channel Status')}
        </span>
      }
      description={t('24h heartbeat history')}
      loading={uptimeQuery.isLoading}
      error={errorMessage}
      onRetry={handleRefresh}
      empty={!rows.length}
      emptyMessage={t('No channel status monitoring configured')}
      height='h-80'
      contentClassName='p-0'
      headerActions={
        <Button
          variant='ghost'
          size='sm'
          onClick={handleRefresh}
          disabled={uptimeQuery.isFetching}
          className='size-7 p-0'
          aria-label={t('Refresh')}
        >
          <RotateCw
            className={cn('size-3.5', uptimeQuery.isFetching && 'animate-spin')}
            aria-hidden='true'
          />
        </Button>
      }
    >
      <ScrollArea className='h-80'>
        {rows.map((item) => (
          <UptimeRow key={`${item.key}:${item.probeModel}`} item={item} />
        ))}
      </ScrollArea>
    </PanelWrapper>
  )
}
