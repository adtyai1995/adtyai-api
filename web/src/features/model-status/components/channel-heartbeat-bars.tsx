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

import type { ModelProbeHeartbeat } from '../api'
import {
  HEALTH_TONE,
  healthLabel,
  hourlyOutcome,
  latencyLabel,
  sourceLabel,
} from '../lib/channel-labels'
import {
  binaryHealth,
  hasReading,
  legacyProbeHour,
  nonNegative,
} from '../lib/channel-monitoring'
import {
  formatLatency,
  type ChannelStatusCardItem,
} from '../lib/channel-status'

const HOUR_MS = 3600000
const HOURS = 24

// Anchor the window to the server snapshot, not the viewer's clock.
function hourlyWindow(heartbeats: ModelProbeHeartbeat[], legacy: boolean) {
  const samples = heartbeats
    .map((hb) => ({ hb, at: Date.parse(hb.time) }))
    .filter(({ at }) => Number.isFinite(at))
  const end = samples.length
    ? Math.max(...samples.map(({ at }) => at))
    : Date.now()
  const bySlot = new Map<number, ModelProbeHeartbeat[]>()
  for (const { hb, at } of samples) {
    const offset = Math.floor((end - at) / HOUR_MS)
    const slot = bySlot.get(offset)
    if (slot) slot.push(hb)
    else bySlot.set(offset, [hb])
  }
  return Array.from({ length: HOURS }, (_, i) => {
    const offset = HOURS - 1 - i
    const hour = end - offset * HOUR_MS
    const from = formatShanghai(hour - HOUR_MS, 'MM-DD HH:mm')
    const to = formatShanghai(hour, 'HH:mm')
    const slot = bySlot.get(offset)
    const hb = legacy && slot ? legacyProbeHour(slot) : slot?.[0]
    return { offset, time: `${from}–${to}`, hb }
  })
}

export const ChannelHeartbeatBars = memo(function ChannelHeartbeatBars(props: {
  item: ChannelStatusCardItem
  compact?: boolean
}) {
  const { t } = useTranslation()
  const { item, compact } = props
  const hours = useMemo(
    () => hourlyWindow(item.heartbeats, item.legacy),
    [item.heartbeats, item.legacy]
  )
  const [focusIndex, setFocusIndex] = useState(HOURS - 1)

  return (
    <div className='space-y-1'>
      <div
        role='group'
        aria-label={t('24h heartbeat history')}
        className={cn(
          'flex w-full items-center',
          compact ? 'h-3 gap-px' : 'h-4.5 gap-[3px]'
        )}
      >
        <Tooltip disableHoverablePopup>
          {({ payload }) => (
            <>
              {hours.map(({ offset, time, hb }, index) => {
                const health = hb?.health ?? binaryHealth(hb?.status)
                const source = hb?.source ?? 'unknown'
                const local = source === 'active' || source === 'traffic'
                const parts = [t('Hourly history'), time]
                if (source !== 'unknown') parts.push(sourceLabel(source, t))
                parts.push(
                  local ? hourlyOutcome(health, t) : healthLabel(health, t)
                )
                if (
                  (source === 'traffic' || source === 'unknown') &&
                  item.trafficDataStatus === 'insufficient_samples'
                ) {
                  parts.push(
                    t(
                      'Low sample volume. Only hours that reach the failure threshold show an incident.'
                    )
                  )
                }
                if (
                  local &&
                  !item.trafficExpired &&
                  !item.activeExpired &&
                  item.trafficDataStatus !== 'insufficient_samples' &&
                  hasReading(health) &&
                  nonNegative(hb?.ping) !== null
                ) {
                  parts.push(
                    `${latencyLabel(item.latencyKind, t)} ${formatLatency(hb?.ping)}`
                  )
                }
                const label = parts.join(' · ')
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
                          compact ? 'rounded-xs' : 'rounded-full',
                          hasReading(health)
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
      {!compact && (
        <div className='text-muted-foreground flex items-center justify-between text-[11px]'>
          <span>{t('Hourly history')}</span>
          <span>{t('Last 24h')}</span>
        </div>
      )}
    </div>
  )
})
