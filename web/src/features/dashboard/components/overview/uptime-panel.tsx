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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { ScrollArea } from '@/components/ui/scroll-area'
import { ChannelStatusCard } from '@/features/model-status/components/channel-status-card'
import { useModelProbeStatus } from '@/features/model-status/hooks/use-model-probe-status'
import { usePreviewHour } from '@/features/model-status/hooks/use-preview-hour'
import { resolveChannelCard } from '@/features/model-status/lib/channel-status'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { PanelWrapper } from '../ui/panel-wrapper'

export function UptimePanel() {
  const { t } = useTranslation()
  const groupDisplay = useGroupDisplay()

  const uptimeQuery = useModelProbeStatus({ refetchInterval: 60_000 })
  const monitorHour = usePreviewHour()
  const rows = useMemo(
    () =>
      [...uptimeQuery.groups]
        .sort((a, b) => groupDisplay.compare(a.groupId ?? '', b.groupId ?? ''))
        .map((group, index) =>
          resolveChannelCard(group, index, groupDisplay.name, monitorHour)
        ),
    [uptimeQuery.groups, groupDisplay, monitorHour]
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
      description={t('Official status · channel success rate')}
      loading={uptimeQuery.isLoading}
      error={errorMessage}
      onRetry={handleRefresh}
      empty={!rows.length}
      emptyMessage={t('No channel status monitoring configured')}
      height='h-80'
      contentClassName='p-0 sm:p-0'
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
          <ChannelStatusCard key={item.key} item={item} compact />
        ))}
      </ScrollArea>
    </PanelWrapper>
  )
}
