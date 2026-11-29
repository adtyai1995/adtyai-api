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
import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DateTimePicker } from '@/components/datetime-picker'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import {
  cancelSystemTask,
  getCurrentLogCleanupTask,
  getSystemTask,
  startLogCleanupTask,
} from '../api'
import type { LogCleanupTask } from '../types'

const HOURS_IN_DAY = 24

const getDateHoursAgo = (hours: number) => {
  const date = new Date()
  date.setHours(date.getHours() - hours)
  return date
}

const getDateDaysAgo = (days: number) => getDateHoursAgo(days * HOURS_IN_DAY)

const logCleanupRetentionDays = 90

const quickSelectOptions = [
  {
    label: '90 days',
    getValue: () => getDateDaysAgo(logCleanupRetentionDays),
  },
  {
    label: '180 days',
    getValue: () => getDateDaysAgo(180),
  },
]

function isActiveLogCleanupTask(task: LogCleanupTask | null) {
  return task?.status === 'pending' || task?.status === 'running'
}

/**
 * The history log module of the log maintenance page. It deletes the logs
 * created before a chosen time as a background task and shows its progress.
 */
export function HistoryLogCleanup() {
  const { t } = useTranslation()
  const titleId = useId()
  const [purgeDate, setPurgeDate] = useState<Date | undefined>(() =>
    getDateDaysAgo(logCleanupRetentionDays)
  )
  const [isStartingLogCleanup, setIsStartingLogCleanup] = useState(false)
  const [isCancellingLogCleanup, setIsCancellingLogCleanup] = useState(false)
  const [logCleanupTask, setLogCleanupTask] = useState<LogCleanupTask | null>(
    null
  )
  const [showConfirmDialog, setShowConfirmDialog] = useState(false)

  useEffect(() => {
    let cancelled = false

    async function fetchCurrentLogCleanupTask() {
      try {
        const res = await getCurrentLogCleanupTask()
        if (!cancelled && res.success && res.data) {
          setLogCleanupTask(res.data)
        }
      } catch {
        /* ignore */
      }
    }

    fetchCurrentLogCleanupTask()

    return () => {
      cancelled = true
    }
  }, [])

  const purgeTimestamp = useMemo(() => {
    if (!purgeDate) return null
    return Math.floor(purgeDate.getTime() / 1000)
  }, [purgeDate])

  const formattedPurgeDate = useMemo(() => {
    if (!purgeDate) return ''
    return formatTimestampToDate(purgeDate.getTime(), 'milliseconds')
  }, [purgeDate])

  const logCleanupActive = isActiveLogCleanupTask(logCleanupTask)
  const logCleanupState = logCleanupTask?.state
  const logCleanupProgress = Math.min(
    100,
    Math.max(0, logCleanupState?.progress ?? 0)
  )
  const logCleanupProcessed = logCleanupState?.processed ?? 0
  const logCleanupTotal = logCleanupState?.total ?? 0
  const logCleanupTaskId = logCleanupTask?.task_id

  useEffect(() => {
    if (!logCleanupTaskId || !logCleanupActive) return

    let cancelled = false
    let inFlight = false
    let timerId: number | null = null

    const clearScheduledPoll = () => {
      if (timerId !== null) {
        window.clearTimeout(timerId)
        timerId = null
      }
    }

    const scheduleNextPoll = () => {
      if (cancelled || document.visibilityState !== 'visible') return
      clearScheduledPoll()
      timerId = window.setTimeout(() => {
        timerId = null
        void pollTaskStatus()
      }, 1000)
    }

    const pollTaskStatus = async () => {
      if (cancelled || inFlight || document.visibilityState !== 'visible') {
        return
      }
      inFlight = true
      let shouldContinue = true
      try {
        const res = await getSystemTask(logCleanupTaskId)
        if (cancelled || !res.success || !res.data) return

        setLogCleanupTask(res.data)
        if (!isActiveLogCleanupTask(res.data)) {
          shouldContinue = false
          if (res.data.status === 'succeeded') {
            const count =
              res.data.result?.deleted_count ?? res.data.state?.processed ?? 0
            toast.success(
              count > 0
                ? t('{{count}} log entries removed.', { count })
                : t('No log entries matched the selected time.')
            )
          } else if (res.data.status === 'failed') {
            handleServerError(res.data, t('Failed to clean logs'))
          }
        }
      } catch {
        /* keep polling */
      } finally {
        inFlight = false
        if (!cancelled && shouldContinue) {
          scheduleNextPoll()
        }
      }
    }

    const handleVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        clearScheduledPoll()
        void pollTaskStatus()
      } else {
        clearScheduledPoll()
      }
    }

    document.addEventListener('visibilitychange', handleVisibilityChange)
    scheduleNextPoll()

    return () => {
      cancelled = true
      clearScheduledPoll()
      document.removeEventListener('visibilitychange', handleVisibilityChange)
    }
  }, [logCleanupActive, logCleanupTaskId, t])

  const handleRequestCleanLogs = () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setShowConfirmDialog(true)
  }

  const handleCancelCleanup = async () => {
    if (!logCleanupTaskId) return
    setIsCancellingLogCleanup(true)
    try {
      const res = await cancelSystemTask(logCleanupTaskId)
      if (!res.success || !res.data) {
        throw createServerError(res, t('Failed to clean logs'))
      }
      setLogCleanupTask(res.data)
    } catch (error) {
      handleServerError(
        error,
        error instanceof Error ? error.message : t('Failed to clean logs')
      )
    } finally {
      setIsCancellingLogCleanup(false)
    }
  }

  const handleCleanLogs = async () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setIsStartingLogCleanup(true)
    try {
      const res = await startLogCleanupTask(purgeTimestamp)
      if (!res.success) {
        throw createServerError(res, t('Failed to clean logs'))
      }
      if (!res.data) {
        throw new Error(t('Failed to clean logs'))
      }
      setLogCleanupTask(res.data)
      setShowConfirmDialog(false)
      toast.success(t('Log cleanup task started.'))
    } catch (error) {
      const message =
        error instanceof Error ? error.message : t('Failed to clean logs')
      handleServerError(error, message)
    } finally {
      setIsStartingLogCleanup(false)
    }
  }

  return (
    <div
      role='group'
      aria-labelledby={titleId}
      className='flex min-w-0 flex-col gap-4'
    >
      <div>
        <h4
          id={titleId}
          className='text-[15px] leading-snug font-semibold tracking-tight'
        >
          {t('Clean history logs')}
        </h4>
        <p className='text-dim mt-1 text-[12.5px] leading-relaxed'>
          {t(
            'Deletes usage logs older than 90 days. Top-up, refund, and adjustment records stay.'
          )}
        </p>
      </div>
      <div className='max-w-md'>
        <DateTimePicker value={purgeDate} onChange={setPurgeDate} />
      </div>
      <div className='flex flex-wrap gap-3'>
        {quickSelectOptions.map((option) => (
          <Button
            key={option.label}
            type='button'
            variant='outline'
            onClick={() => setPurgeDate(option.getValue())}
          >
            {t(option.label)}
          </Button>
        ))}
        <Button
          type='button'
          variant='destructive'
          onClick={handleRequestCleanLogs}
          disabled={isStartingLogCleanup || logCleanupActive}
        >
          {isStartingLogCleanup || logCleanupActive
            ? t('Cleaning...')
            : t('Clean logs')}
        </Button>
        {logCleanupActive && (
          <Button
            type='button'
            variant='outline'
            onClick={handleCancelCleanup}
            disabled={isCancellingLogCleanup || !logCleanupTaskId}
          >
            {t('Cancel')}
          </Button>
        )}
      </div>
      {logCleanupTask && (
        <div className='rounded-md border p-3'>
          <div className='mb-2 flex items-center justify-between gap-3 text-sm'>
            <span className='font-medium'>{t('Log cleanup progress')}</span>
            <span className='text-muted-foreground tabular-nums'>
              {logCleanupProgress}%
            </span>
          </div>
          <Progress value={logCleanupProgress} />
          <div className='text-muted-foreground mt-2 text-xs'>
            {t('{{processed}} of {{total}} log entries processed.', {
              processed: logCleanupProcessed,
              total: logCleanupTotal,
            })}
          </div>
          {logCleanupTask.status === 'failed' && logCleanupTask.error && (
            <div className='text-destructive mt-2 text-xs'>
              {logCleanupTask.error}
            </div>
          )}
        </div>
      )}

      <ConfirmDialog
        open={showConfirmDialog}
        onOpenChange={setShowConfirmDialog}
        title={t('Confirm log cleanup')}
        desc={
          <>
            {formattedPurgeDate
              ? t(
                  'This will permanently remove all log entries created before {{date}}.',
                  { date: formattedPurgeDate }
                )
              : t(
                  'This will permanently remove log entries before the selected timestamp.'
                )}{' '}
            {t('This action cannot be undone.')}
          </>
        }
        cancelBtnText={t('Cancel')}
        confirmText={isStartingLogCleanup ? t('Cleaning...') : t('Delete logs')}
        destructive
        isLoading={isStartingLogCleanup}
        handleConfirm={handleCleanLogs}
      />
    </div>
  )
}
