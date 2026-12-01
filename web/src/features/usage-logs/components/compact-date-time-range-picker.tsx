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
import { CalendarDays } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { cn } from '@/lib/utils'

const SHANGHAI_OFFSET_MS = 8 * 3600 * 1000

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

function toShanghaiParts(date: Date) {
  const shifted = new Date(date.getTime() + SHANGHAI_OFFSET_MS)
  return {
    year: shifted.getUTCFullYear(),
    month: shifted.getUTCMonth() + 1,
    day: shifted.getUTCDate(),
    weekday: shifted.getUTCDay(),
    hour: shifted.getUTCHours(),
    minute: shifted.getUTCMinutes(),
    second: shifted.getUTCSeconds(),
  }
}

function shanghaiWallDate(
  year: number,
  month: number,
  day: number,
  hour: number,
  minute: number,
  second: number,
  ms = 0
): Date {
  return new Date(
    Date.UTC(year, month - 1, day, hour, minute, second, ms) -
      SHANGHAI_OFFSET_MS
  )
}

function formatShanghaiDateTime(date: Date): string {
  const p = toShanghaiParts(date)
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)} ${pad2(p.hour)}:${pad2(p.minute)}:${pad2(p.second)}`
}

function toInputValue(date?: Date): string {
  if (!date) return ''
  const p = toShanghaiParts(date)
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}T${pad2(p.hour)}:${pad2(p.minute)}:${pad2(p.second)}`
}

function fromInputValue(value: string): Date | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const normalized = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(trimmed)
    ? `${trimmed}:00`
    : trimmed
  const withOffset = /(?:Z|[+-]\d{2}:\d{2})$/i.test(normalized)
    ? normalized
    : `${normalized}+08:00`
  const date = new Date(withOffset)
  return Number.isNaN(date.getTime()) ? undefined : date
}

interface CompactDateTimeRangePickerProps {
  start?: Date
  end?: Date
  onChange: (range: { start?: Date; end?: Date }) => void
  className?: string
}

export function CompactDateTimeRangePicker({
  start,
  end,
  onChange,
  className,
}: CompactDateTimeRangePickerProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [draftStart, setDraftStart] = useState(toInputValue(start))
  const [draftEnd, setDraftEnd] = useState(toInputValue(end))
  const [rangeError, setRangeError] = useState<string | null>(null)

  const label = useMemo(() => {
    if (!start && !end) return t('Date Range')
    const startText = start ? formatShanghaiDateTime(start) : '-'
    const endText = end ? formatShanghaiDateTime(end) : '-'
    return `${startText} ~ ${endText}`
  }, [end, start, t])

  const mobileLabel = useMemo(() => {
    if (!start || !end) return label
    const sp = toShanghaiParts(start)
    const ep = toShanghaiParts(end)
    if (sp.year === ep.year && sp.month === ep.month && sp.day === ep.day) {
      return `${pad2(sp.month)}/${pad2(sp.day)} ${pad2(sp.hour)}:${pad2(sp.minute)}:${pad2(sp.second)}–${pad2(ep.hour)}:${pad2(ep.minute)}:${pad2(ep.second)}`
    }
    return label
  }, [start, end, label])

  const handleOpenChange = (nextOpen: boolean) => {
    if (nextOpen) {
      setDraftStart(toInputValue(start))
      setDraftEnd(toInputValue(end))
      setRangeError(null)
    }
    setOpen(nextOpen)
  }

  const applyDraft = () => {
    const parsedStart = fromInputValue(draftStart)
    const parsedEnd = fromInputValue(draftEnd)
    if (
      parsedStart &&
      parsedEnd &&
      parsedStart.getTime() > parsedEnd.getTime()
    ) {
      setRangeError(t('End time must be after start time'))
      return
    }
    setRangeError(null)
    onChange({
      start: parsedStart,
      end: parsedEnd,
    })
    setOpen(false)
  }

  const applyPreset = (kind: 'today' | '7d' | 'week' | '30d' | 'month') => {
    const p = toShanghaiParts(new Date())
    const todayEnd = shanghaiWallDate(p.year, p.month, p.day, 23, 59, 59, 999)
    const presets = {
      today: {
        start: shanghaiWallDate(p.year, p.month, p.day, 0, 0, 0, 0),
        end: todayEnd,
      },
      '7d': {
        start: shanghaiWallDate(p.year, p.month, p.day - 6, 0, 0, 0, 0),
        end: todayEnd,
      },
      week: {
        start: shanghaiWallDate(p.year, p.month, p.day - p.weekday, 0, 0, 0, 0),
        end: shanghaiWallDate(
          p.year,
          p.month,
          p.day + (6 - p.weekday),
          23,
          59,
          59,
          999
        ),
      },
      '30d': {
        start: shanghaiWallDate(p.year, p.month, p.day - 29, 0, 0, 0, 0),
        end: todayEnd,
      },
      month: {
        start: shanghaiWallDate(p.year, p.month, 1, 0, 0, 0, 0),
        end: shanghaiWallDate(p.year, p.month + 1, 0, 23, 59, 59, 999),
      },
    }
    const range = presets[kind]
    setDraftStart(toInputValue(range.start))
    setDraftEnd(toInputValue(range.end))
    setRangeError(null)
    onChange(range)
    setOpen(false)
  }

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger
        render={
          <Button
            type='button'
            variant='outline'
            aria-label={label}
            className={cn(
              'w-full justify-start gap-2 px-2.5 text-sm leading-5 font-normal tabular-nums',
              !start && !end && 'text-muted-foreground',
              className
            )}
          />
        }
      >
        <CalendarDays className='text-muted-foreground size-4 shrink-0' />
        <span className='hidden truncate sm:block'>{label}</span>
        <span className='min-w-0 [overflow-wrap:anywhere] whitespace-normal sm:hidden'>
          {mobileLabel}
        </span>
      </PopoverTrigger>
      <PopoverContent
        align='start'
        className='w-[min(520px,calc(100vw-2rem))] p-3'
      >
        <div className='space-y-3'>
          <div className='grid gap-2 sm:grid-cols-[1fr_auto_1fr] sm:items-end'>
            <div className='space-y-1.5'>
              <div className='text-muted-foreground text-xs'>
                {t('Start Time')}
              </div>
              <Input
                type='datetime-local'
                step={1}
                value={draftStart}
                aria-label={t('Start Time')}
                onChange={(e) => {
                  setDraftStart(e.target.value)
                  setRangeError(null)
                }}
                className='h-8 text-sm leading-5 tabular-nums'
              />
            </div>
            <span className='text-muted-foreground hidden pb-2 text-xs sm:block'>
              ~
            </span>
            <div className='space-y-1.5'>
              <div className='text-muted-foreground text-xs'>
                {t('End Time')}
              </div>
              <Input
                type='datetime-local'
                step={1}
                value={draftEnd}
                aria-label={t('End Time')}
                onChange={(e) => {
                  setDraftEnd(e.target.value)
                  setRangeError(null)
                }}
                className='h-8 text-sm leading-5 tabular-nums'
              />
            </div>
          </div>

          {rangeError && (
            <p role='alert' className='text-destructive text-xs'>
              {rangeError}
            </p>
          )}

          <div className='flex flex-wrap gap-1.5'>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('today')}
            >
              {t('Today')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('7d')}
            >
              {t('7 Days')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('week')}
            >
              {t('This week')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('30d')}
            >
              {t('30 Days')}
            </Button>
            <Button
              type='button'
              variant='secondary'
              size='sm'
              className='h-7 flex-1 px-2 text-xs'
              onClick={() => applyPreset('month')}
            >
              {t('Current month')}
            </Button>
          </div>

          <div className='flex justify-end'>
            <Button
              variant='brand'
              size='sm'
              className='h-8'
              onClick={applyDraft}
            >
              {t('Confirm')}
            </Button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  )
}
