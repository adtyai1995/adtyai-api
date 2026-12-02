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
import { ChevronDownIcon } from 'lucide-react'
import * as React from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Calendar } from '@/components/ui/calendar'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'
import dayjs, { formatShanghai, SHANGHAI_UTC_OFFSET_MINUTES } from '@/lib/dayjs'
import { cn } from '@/lib/utils'

interface DateTimePickerProps {
  value?: Date
  onChange?: (date: Date | undefined) => void
  placeholder?: string
  className?: string
}

/** Project a real instant into a local-midnight Date whose Y/M/D match Asia/Shanghai for Calendar display. */
function toShanghaiCalendarDate(instant: Date): Date {
  const d = dayjs(instant).utcOffset(SHANGHAI_UTC_OFFSET_MINUTES)
  return new Date(d.year(), d.month(), d.date())
}

/** Combine a Calendar wall-clock Y/M/D with HH:mm[:ss] as a fixed Asia/Shanghai (UTC+8) instant. */
function fromShanghaiWallDateTime(
  year: number,
  monthZeroBased: number,
  day: number,
  timeStr: string
): Date {
  const [hours = 0, minutes = 0, seconds = 0] = timeStr.split(':').map(Number)
  return new Date(
    Date.UTC(year, monthZeroBased, day, hours, minutes, seconds) -
      SHANGHAI_UTC_OFFSET_MINUTES * 60_000
  )
}

export function DateTimePicker(props: DateTimePickerProps) {
  const { t, i18n } = useTranslation()
  const placeholderText = props.placeholder ?? t('Select date')
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const shanghaiToday = React.useMemo(
    () => toShanghaiCalendarDate(new Date()),
    []
  )
  const currentYear = shanghaiToday.getFullYear()
  const [open, setOpen] = React.useState(false)
  const [date, setDate] = React.useState<Date | undefined>(props.value)
  const [month, setMonth] = React.useState<Date | undefined>(() =>
    props.value ? toShanghaiCalendarDate(props.value) : undefined
  )
  const [time, setTime] = React.useState<string>(() =>
    props.value ? formatShanghai(props.value, 'HH:mm:ss') : '00:00:00'
  )

  React.useEffect(() => {
    setDate(props.value)
    setMonth(props.value ? toShanghaiCalendarDate(props.value) : undefined)
    if (props.value) {
      setTime(formatShanghai(props.value, 'HH:mm:ss'))
    }
  }, [props.value])

  const handleDateSelect = (selectedDate: Date | undefined) => {
    if (selectedDate) {
      const newDate = fromShanghaiWallDateTime(
        selectedDate.getFullYear(),
        selectedDate.getMonth(),
        selectedDate.getDate(),
        time
      )
      setDate(newDate)
      setMonth(toShanghaiCalendarDate(newDate))
      props.onChange?.(newDate)
      setOpen(false)
    } else {
      setDate(undefined)
      setMonth(undefined)
      props.onChange?.(undefined)
    }
  }

  const handleTimeChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const newTime = e.target.value
    // The browser reports an emptied or half-cleared field as ''. Keep the
    // current time: the field shows it again and no invalid date goes out.
    if (!newTime) return
    setTime(newTime)

    if (date) {
      // A browser may omit :00 seconds from the value.
      const current = dayjs(date).utcOffset(SHANGHAI_UTC_OFFSET_MINUTES)
      const newDate = fromShanghaiWallDateTime(
        current.year(),
        current.month(),
        current.date(),
        newTime
      )
      setDate(newDate)
      props.onChange?.(newDate)
    }
  }

  const handleClear = () => {
    setDate(undefined)
    setMonth(undefined)
    setTime('00:00:00')
    props.onChange?.(undefined)
  }

  const calendarSelected = date ? toShanghaiCalendarDate(date) : undefined

  return (
    <div className={cn('flex gap-2', props.className)}>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          render={
            <Button
              variant='outline'
              className={cn(
                'flex-1 justify-between font-normal',
                !date && 'text-muted-foreground'
              )}
            />
          }
        >
          {date ? formatShanghai(date, 'YYYY-MM-DD') : placeholderText}
          <ChevronDownIcon className='h-4 w-4 opacity-50' />
        </PopoverTrigger>
        <PopoverContent className='w-auto overflow-hidden p-0' align='start'>
          <Calendar
            selected={calendarSelected}
            month={month}
            today={shanghaiToday}
            onMonthChange={setMonth}
            onSelect={handleDateSelect}
            locale={locale}
            startMonth={new Date(currentYear - 100, 0)}
            endMonth={new Date(currentYear + 100, 11)}
          />
        </PopoverContent>
      </Popover>
      <Input
        type='time'
        step={1}
        value={time}
        aria-label={t('Time')}
        onChange={handleTimeChange}
        className='w-32 appearance-none [&::-webkit-calendar-picker-indicator]:hidden [&::-webkit-calendar-picker-indicator]:appearance-none'
        disabled={!date}
      />
      {date && (
        <Button
          type='button'
          variant='outline'
          size='icon'
          onClick={handleClear}
          className='shrink-0'
          aria-label={t('Clear')}
        >
          <span aria-hidden='true'>✕</span>
        </Button>
      )}
    </div>
  )
}
