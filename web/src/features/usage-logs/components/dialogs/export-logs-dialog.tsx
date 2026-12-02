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
import { useQueryClient } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { Loader2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { useStatus } from '@/hooks/use-status'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { formatShanghai } from '@/lib/dayjs'
import { handleServerError } from '@/lib/handle-server-error'
import { STATUS_QUERY_KEY, type StatusData } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { exportLogs } from '../../api'
import {
  downloadCsvParts,
  getLogCsvHeader,
  getLogCsvRow,
  toCsvLine,
} from '../../lib/export'
import { buildApiParams, getDefaultTimeRange } from '../../lib/utils'
import { CompactDateTimeRangePicker } from '../compact-date-time-range-picker'
import { useLogsViewScope } from '../usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const DAY_MS = 24 * 60 * 60 * 1000
const DEFAULT_MAX_RANGE_DAYS = 365
const EXPORT_CHUNK_ROW_LIMIT = 1000

/**
 * Export button for the common logs page. It asks for the time range, then
 * downloads the logs of the current view with the page's other filters as a
 * CSV file. Administrators in the all-users view export every user's logs.
 */
export function ExportLogsDialog() {
  const { t } = useTranslation()
  const groupDisplay = useGroupDisplay()
  const searchParams = route.useSearch()
  const { isAdminView } = useLogsViewScope()
  const user = useAuthStore((state) => state.auth.user)
  const canExportAll = canAdmin(user, ADTY_PERMISSIONS.LOG_EXPORT)
  const { status } = useStatus()
  const queryClient = useQueryClient()
  const [open, setOpen] = useState(false)
  const [range, setRange] = useState<{ start?: Date; end?: Date }>({})
  const [exportedCount, setExportedCount] = useState<number | null>(null)
  const abortRef = useRef<AbortController | null>(null)
  const exportAllowed = isAdminView
    ? canExportAll
    : status?.log_export_enabled !== false

  useEffect(() => {
    if (!exportAllowed) abortRef.current?.abort()
    return () => abortRef.current?.abort()
  }, [exportAllowed, isAdminView])

  if (isAdminView && !canExportAll) return null
  if (!isAdminView && status?.log_export_enabled === false) return null

  const maxDays = status?.log_max_range_days || DEFAULT_MAX_RANGE_DAYS
  const startMs = range.start?.getTime()
  const endMs = range.end?.getTime()
  let rangeError: string | null = null
  if (startMs !== undefined && endMs !== undefined) {
    if (endMs < startMs) {
      rangeError = t('End time must be after start time')
    } else if (Math.min(endMs, Date.now()) - startMs > maxDays * DAY_MS) {
      rangeError = t('The time range cannot exceed {{days}} days', {
        days: maxDays,
      })
    }
  }
  const exporting = exportedCount !== null
  const canExport =
    startMs !== undefined && endMs !== undefined && !rangeError && !exporting

  const handleOpenChange = (nextOpen: boolean) => {
    if (nextOpen) {
      const defaults = getDefaultTimeRange()
      setRange({
        start: searchParams.startTime
          ? new Date(searchParams.startTime)
          : defaults.start,
        end: searchParams.endTime
          ? new Date(searchParams.endTime)
          : defaults.end,
      })
    } else {
      abortRef.current?.abort()
    }
    setOpen(nextOpen)
  }

  const handleExport = async () => {
    const canDispatch = () =>
      isAdminView
        ? canAdmin(
            useAuthStore.getState().auth.user,
            ADTY_PERMISSIONS.LOG_EXPORT
          )
        : (
            queryClient.getQueryData<StatusData | null>(STATUS_QUERY_KEY) ??
            status
          )?.log_export_enabled !== false
    if (!exportAllowed || !canDispatch()) {
      return
    }
    if (!range.start || !range.end) return
    const controller = new AbortController()
    abortRef.current = controller
    const blobParts: BlobPart[] = []
    let chunkLines: string[] = [toCsvLine(getLogCsvHeader(isAdminView, t))]
    let processedRows = 0
    const flushChunk = () => {
      if (chunkLines.length === 0) return
      blobParts.push(
        new Blob([chunkLines.join('')], { type: 'text/csv;charset=utf-8' })
      )
      chunkLines = []
    }
    const releaseBuffers = () => {
      chunkLines = []
      blobParts.length = 0
    }
    controller.signal.addEventListener('abort', releaseBuffers, { once: true })
    setExportedCount(0)
    try {
      const { count, truncated, maxRows } = await exportLogs(
        {
          ...buildApiParams({
            page: 1,
            pageSize: 1,
            searchParams,
            isAdmin: isAdminView,
          }),
          p: undefined,
          page_size: undefined,
          start_timestamp: Math.floor(range.start.getTime() / 1000),
          end_timestamp: Math.floor(range.end.getTime() / 1000),
        },
        isAdminView,
        {
          signal: controller.signal,
          beforeRequest: () => {
            if (!canDispatch()) controller.abort()
          },
          onLog: (log) => {
            if (controller.signal.aborted) return
            chunkLines.push(
              toCsvLine(getLogCsvRow(log, isAdminView, t, groupDisplay.name))
            )
            processedRows += 1
            if (chunkLines.length >= EXPORT_CHUNK_ROW_LIMIT) {
              flushChunk()
            }
            if (processedRows % 500 === 0) {
              setExportedCount(processedRows)
            }
          },
        }
      )
      if (!canDispatch()) controller.abort()
      controller.signal.throwIfAborted()
      flushChunk()
      downloadCsvParts(
        `usage-logs-${formatShanghai(range.start, 'YYYYMMDD')}-${formatShanghai(range.end, 'YYYYMMDD')}.csv`,
        blobParts
      )
      if (truncated) {
        toast.warning(
          t(
            'Exported {{count}} logs (reached the {{max}} row limit; narrow the date range to export earlier records)',
            { count, max: maxRows ?? count }
          )
        )
      } else {
        toast.success(t('Exported {{count}} logs', { count }))
      }
      setOpen(false)
    } catch (error) {
      if (!controller.signal.aborted) {
        handleServerError(error, t('Failed to export logs'))
      }
    } finally {
      releaseBuffers()
      abortRef.current = null
      setExportedCount(null)
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={handleOpenChange}
      trigger={
        <Button type='button' variant='outline'>
          {t('Export')}
        </Button>
      }
      title={t('Export logs')}
      description={t(
        'Choose a time range of up to {{days}} days. The other filters on this page also apply.',
        { days: maxDays }
      )}
      contentClassName='sm:max-w-md'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => handleOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            onClick={handleExport}
            disabled={!canExport}
            aria-busy={exporting}
          >
            {exporting && <Loader2 className='animate-spin' />}
            {t('Export')}
          </Button>
        </>
      }
    >
      <div className='space-y-2'>
        <CompactDateTimeRangePicker
          start={range.start}
          end={range.end}
          onChange={setRange}
        />
        {rangeError && (
          <p role='alert' className='text-destructive text-sm'>
            {rangeError}
          </p>
        )}
        {exporting && (
          <p aria-live='polite' className='text-muted-foreground text-sm'>
            {t('Exported {{count}} logs', { count: exportedCount })}
          </p>
        )}
      </div>
    </Dialog>
  )
}
