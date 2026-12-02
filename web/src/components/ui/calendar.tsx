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
import { ChevronLeft, ChevronRight } from 'lucide-react'
import * as React from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import dayjs from '@/lib/dayjs'
import { cn } from '@/lib/utils'

export interface CalendarProps {
  selected?: Date
  month?: Date
  today?: Date
  onMonthChange?: (month: Date) => void
  onSelect?: (date: Date | undefined) => void
  locale?: string
  startMonth?: Date
  endMonth?: Date
  showOutsideDays?: boolean
  className?: string
}

const DAYS_IN_WEEK = 7
const GRID_CELLS = 42

function buildMonthGrid(viewYear: number, viewMonth: number): Date[] {
  const firstOfMonth = dayjs(new Date(viewYear, viewMonth, 1))
  const startOffset = firstOfMonth.day() // 0 (Sun) .. 6 (Sat)
  const gridStart = firstOfMonth.subtract(startOffset, 'day')
  const cells: Date[] = []
  for (let i = 0; i < GRID_CELLS; i += 1) {
    cells.push(gridStart.add(i, 'day').toDate())
  }
  return cells
}

function isSameDay(a: Date | undefined, b: Date): boolean {
  if (!a) return false
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  )
}

export function Calendar(props: CalendarProps) {
  const { t } = useTranslation()
  const fallbackToday = React.useMemo(() => new Date(), [])
  const today = props.today ?? fallbackToday
  const currentYear = today.getFullYear()
  const minYear = props.startMonth?.getFullYear() ?? currentYear - 100
  const maxYear = props.endMonth?.getFullYear() ?? currentYear + 100
  const showOutsideDays = props.showOutsideDays ?? true

  const [internalMonth, setInternalMonth] = React.useState<Date>(
    () => props.month ?? props.selected ?? today
  )
  const activeMonth = props.month ?? internalMonth
  const viewYear = activeMonth.getFullYear()
  const viewMonth = activeMonth.getMonth()

  const setViewMonth = (next: Date) => {
    const clampedYear = Math.min(maxYear, Math.max(minYear, next.getFullYear()))
    const clamped = new Date(clampedYear, next.getMonth(), 1)
    setInternalMonth(clamped)
    props.onMonthChange?.(clamped)
  }

  const weekdayLabels = React.useMemo(() => {
    const formatter = new Intl.DateTimeFormat(props.locale, {
      weekday: 'short',
    })
    // 2024-01-07 is a Sunday.
    return Array.from({ length: DAYS_IN_WEEK }, (_, idx) =>
      formatter.format(new Date(2024, 0, 7 + idx))
    )
  }, [props.locale])

  const monthLabels = React.useMemo(() => {
    const formatter = new Intl.DateTimeFormat(props.locale, { month: 'short' })
    return Array.from({ length: 12 }, (_, idx) =>
      formatter.format(new Date(2024, idx, 1))
    )
  }, [props.locale])

  const years = React.useMemo(() => {
    const list: number[] = []
    for (let y = minYear; y <= maxYear; y += 1) {
      list.push(y)
    }
    return list
  }, [minYear, maxYear])

  const cells = React.useMemo(
    () => buildMonthGrid(viewYear, viewMonth),
    [viewYear, viewMonth]
  )
  const weeks = React.useMemo(() => {
    const rows: Date[][] = []
    for (let i = 0; i < cells.length; i += DAYS_IN_WEEK) {
      rows.push(cells.slice(i, i + DAYS_IN_WEEK))
    }
    return rows
  }, [cells])

  const canGoPrev = viewYear > minYear || viewMonth > 0
  const canGoNext = viewYear < maxYear || viewMonth < 11

  return (
    <div
      data-slot='calendar'
      className={cn(
        'bg-background w-[252px] p-2.5 select-none',
        props.className
      )}
    >
      <div className='mb-2 flex items-center justify-between gap-1'>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          className='size-7 shrink-0'
          disabled={!canGoPrev}
          aria-label={t('Previous month')}
          onClick={() => setViewMonth(new Date(viewYear, viewMonth - 1, 1))}
        >
          <ChevronLeft className='size-4' aria-hidden='true' />
        </Button>
        <div className='flex items-center gap-1'>
          <select
            aria-label={t('Month')}
            value={viewMonth}
            onChange={(event) =>
              setViewMonth(new Date(viewYear, Number(event.target.value), 1))
            }
            className='border-input bg-background hover:bg-accent h-7 rounded-md border px-1.5 text-xs font-medium outline-none'
          >
            {monthLabels.map((label, idx) => (
              <option key={label} value={idx}>
                {label}
              </option>
            ))}
          </select>
          <select
            aria-label={t('Year')}
            value={viewYear}
            onChange={(event) =>
              setViewMonth(new Date(Number(event.target.value), viewMonth, 1))
            }
            className='border-input bg-background hover:bg-accent h-7 rounded-md border px-1.5 text-xs font-medium tabular-nums outline-none'
          >
            {years.map((year) => (
              <option key={year} value={year}>
                {year}
              </option>
            ))}
          </select>
        </div>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          className='size-7 shrink-0'
          disabled={!canGoNext}
          aria-label={t('Next month')}
          onClick={() => setViewMonth(new Date(viewYear, viewMonth + 1, 1))}
        >
          <ChevronRight className='size-4' aria-hidden='true' />
        </Button>
      </div>

      <table className='w-full border-collapse' role='grid'>
        <thead>
          <tr className='flex w-full'>
            {weekdayLabels.map((label) => (
              <th
                key={label}
                scope='col'
                className='text-muted-foreground flex-1 py-1 text-center text-[0.75rem] font-normal'
              >
                {label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {weeks.map((week, rowIdx) => (
            <tr key={rowIdx} className='mt-1 flex w-full'>
              {week.map((day) => {
                const isOutside = day.getMonth() !== viewMonth
                const isSelected = isSameDay(props.selected, day)
                const isToday = isSameDay(today, day)
                if (isOutside && !showOutsideDays) {
                  return <td key={day.toISOString()} className='flex-1 p-0' />
                }
                return (
                  <td
                    key={day.toISOString()}
                    className='flex-1 p-0 text-center'
                  >
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon'
                      aria-label={dayjs(day).format('YYYY-MM-DD')}
                      aria-pressed={isSelected}
                      data-selected={isSelected ? 'true' : undefined}
                      onClick={() => props.onSelect?.(day)}
                      className={cn(
                        'size-8 w-full text-xs font-normal tabular-nums',
                        isOutside && 'text-muted-foreground/50',
                        isToday && !isSelected && 'bg-muted font-medium',
                        isSelected &&
                          'bg-primary text-primary-foreground hover:bg-primary/90 hover:text-primary-foreground font-medium'
                      )}
                    >
                      {day.getDate()}
                    </Button>
                  </td>
                )
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
