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
import { memo, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { dotColorMap } from '@/components/status-badge'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatShanghai } from '@/lib/dayjs'
import { cn } from '@/lib/utils'

import { HEALTH_TONE, healthLabel } from '../lib/channel-labels'
import type { ChannelStatusCardItem } from '../lib/channel-status'

type History = Pick<ChannelStatusCardItem, 'heartbeats' | 'serverTime'>

const HOURS = 24
const HOUR_MS = 3600000

// Each server bucket ends at the supplied time, oldest first.
function hourlyWindow({ heartbeats, serverTime }: History) {
  const samples = heartbeats
    .map((hb) => ({ hb, at: Date.parse(hb.time) }))
    .filter(({ at }) => Number.isFinite(at))
  const end = serverTime
    ? serverTime * 1000
    : Math.max(0, ...samples.map(({ at }) => at))
  const slots = new Map(
    samples.map(({ at, hb }) => [Math.floor((end - at) / HOUR_MS), hb])
  )
  const hours = Array.from({ length: HOURS }, (_, i) => {
    const offset = HOURS - 1 - i
    const hour = end - offset * HOUR_MS
    const time = end
      ? `${formatShanghai(hour - HOUR_MS, 'MM-DD HH:mm')}–${formatShanghai(hour, 'HH:mm')}`
      : ''
    const hb = slots.get(offset)
    let health = hb?.health
    if (!health && hb?.status === 1) health = 'operational'
    if (!health && hb?.status === 0) health = 'major_outage'
    health ??= 'unknown'
    return { offset, time, health, source: hb?.source }
  })
  return {
    hours,
    startLabel: end
      ? formatShanghai(end - HOURS * HOUR_MS, 'MM-DD HH:mm')
      : '—',
    endLabel: end ? formatShanghai(end, 'MM-DD HH:mm') : '—',
  }
}

export const ChannelHeartbeatBars = memo(function ChannelHeartbeatBars({
  heartbeats,
  serverTime,
}: History) {
  const { t } = useTranslation()
  const { hours, startLabel, endLabel } = useMemo(
    () => hourlyWindow({ heartbeats, serverTime }),
    [heartbeats, serverTime]
  )
  const sources = {
    official: t('Official'),
    traffic: t('Site traffic'),
    active: t('Active probe'),
    unknown: '',
  }
  const [focusIndex, setFocusIndex] = useState(HOURS - 1)

  return (
    <div className='space-y-1'>
      <div
        role='group'
        aria-label={t('24h heartbeat history')}
        className='flex h-6 w-full items-center gap-[3px]'
      >
        <Tooltip disableHoverablePopup>
          {({ payload }) => (
            <>
              {hours.map(({ offset, time, health, source }, index) => {
                const label = [
                  t('Hourly history'),
                  time,
                  sources[source ?? 'unknown'],
                  health === 'major_outage'
                    ? t('Service outage')
                    : healthLabel(health, t),
                ]
                  .filter(Boolean)
                  .join(' · ')
                return (
                  <TooltipTrigger
                    key={offset}
                    payload={label}
                    delay={0}
                    render={
                      <span
                        role='img'
                        aria-label={label}
                        tabIndex={index === focusIndex ? 0 : -1}
                        onFocus={() => setFocusIndex(index)}
                        onKeyDown={(event) => {
                          if (
                            event.key !== 'ArrowLeft' &&
                            event.key !== 'ArrowRight'
                          ) {
                            return
                          }
                          event.preventDefault()
                          const target =
                            event.key === 'ArrowLeft'
                              ? event.currentTarget.previousElementSibling
                              : event.currentTarget.nextElementSibling
                          if (target instanceof HTMLElement) target.focus()
                        }}
                        className={cn(
                          'focus-visible:ring-ring h-full min-w-0 flex-1 transition-opacity hover:opacity-75 focus-visible:ring-2',
                          'rounded-full',
                          health !== 'unknown' && health !== 'stale'
                            ? dotColorMap[HEALTH_TONE[health]]
                            : 'bg-muted-foreground/20'
                        )}
                      />
                    }
                  />
                )
              })}
              <TooltipContent side='top' className='text-xs tabular-nums'>
                {typeof payload === 'string' && payload}
              </TooltipContent>
            </>
          )}
        </Tooltip>
      </div>

      <div className='text-muted-foreground flex items-center justify-between text-[11px] tabular-nums'>
        <span>{startLabel}</span>
        <span>{endLabel}</span>
      </div>
    </div>
  )
})
