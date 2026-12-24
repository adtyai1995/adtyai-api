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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { resetMonitorStatus } from '@/features/model-status/lib/reset-status'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorStatus } from '@/lib/server-error-message'
import {
  STATUS_QUERY_KEY,
  STATUS_STORAGE_KEY,
  type StatusData,
} from '@/lib/status-query'

import {
  monitorKey,
  patchMonitorOptions,
  type MonitorSnapshot,
} from '../content/model-probe-options'
import { sourcesKey, statisticsKey } from '../content/model-probe-sources'
import type { SystemOptionsResponse } from '../types'
import { upsertSystemOption } from './use-update-option'

export function useMonitorOptions(initial: MonitorSnapshot) {
  const client = useQueryClient()
  const { t } = useTranslation()
  // An open editor owns its baseline. Background reads (including diagnostics)
  // must never rebase unsaved groups, paid switches or an open source dialog.
  const [snapshot, setSnapshot] = useState(initial)
  const [conflict, setConflict] = useState(false)
  function requireReload() {
    setConflict(true)
  }
  function handleConflict(error: unknown) {
    if (getServerErrorStatus(error) !== 409) return false
    requireReload()
    return true
  }
  const mutation = useMutation({
    mutationFn: patchMonitorOptions,
    retry: false,
    onError: (error) => {
      if (!handleConflict(error)) {
        handleServerError(error, t('Failed to save model probe settings'))
      }
    },
    onSuccess: async (next, request) => {
      setSnapshot(next)
      await Promise.all(
        [monitorKey, ['system-options']].map((queryKey) =>
          client.cancelQueries({ queryKey })
        )
      )
      setAuthQueryData(client, monitorKey, next)
      setAuthQueryData<SystemOptionsResponse>(
        client,
        ['system-options'],
        (current) => {
          if (!current) return current
          let data = current.data
          for (const [key, value] of Object.entries(next.values)) {
            data = upsertSystemOption(data, key, value)
          }
          return { ...current, data }
        }
      )
      void client.invalidateQueries({
        queryKey: ['system-options'],
        refetchType: 'none',
      })
      if ('console_setting.uptime_kuma_enabled' in request.values) {
        try {
          window.localStorage.removeItem(STATUS_STORAGE_KEY)
        } catch {
          /* Storage can be disabled. */
        }
        await client.cancelQueries({ queryKey: STATUS_QUERY_KEY })
        client.setQueryData<StatusData | null>(
          STATUS_QUERY_KEY,
          (current) =>
            current && {
              ...current,
              uptime_kuma_enabled:
                next.values['console_setting.uptime_kuma_enabled'] === 'true',
            }
        )
        void client.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
      }
      // Slow source diagnostics must not hold the editor open after a save,
      // particularly when stopping paid probes.
      void client.invalidateQueries({ queryKey: sourcesKey })
      await Promise.all([
        resetMonitorStatus(client),
        client.invalidateQueries({ queryKey: statisticsKey }),
      ])
      toast.success(t('Setting updated successfully'))
    },
  })
  async function save(values: Record<string, string>) {
    if (conflict || mutation.isPending) return
    try {
      return await mutation.mutateAsync({
        expected_version: snapshot.version,
        values,
      })
    } catch {
      return undefined
    }
  }
  return {
    snapshot,
    save,
    conflict,
    handleConflict,
    requireReload,
    saving: mutation.isPending,
  }
}
