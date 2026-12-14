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
import { z } from 'zod'

import {
  triggerModelProbe,
  type ModelProbeRequest,
  type ProbeTargetResult,
} from '@/features/model-status/api'
import { resetMonitorStatus } from '@/features/model-status/lib/reset-status'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorSources,
  getServerErrorStatus,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { summarizeProbeResult } from '../content/model-probe-types'

export type ProbeConfirmation = {
  probe: ModelProbeRequest
  idempotencyKey: string
}
type Receipt = ProbeConfirmation & { results?: ProbeTargetResult[] }

const required = z.string().trim().min(1)
const receiptSchema = z.object({
  probe: z.union([
    z.strictObject({ expected_version: required, all: z.literal(true) }),
    z.strictObject({
      expected_version: required,
      group_id: required,
      model: required,
    }),
  ]),
  idempotencyKey: required.max(64),
  results: z
    .array(
      z.object({
        groupId: required,
        model: required,
        sent: z.boolean(),
        status: z.enum(['up', 'down', 'unconfirmed', 'skipped']),
      })
    )
    .optional(),
})

// Persist before POST. Reloading only restores the review UI, never sends a request.
function restore(key: string): Receipt | undefined {
  try {
    const raw = sessionStorage.getItem(key)
    if (raw) return receiptSchema.parse(JSON.parse(raw))
  } catch {
    return undefined
  }
}

export function usePaidProbe(handleConflict: (error: unknown) => boolean) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const key = `adty.monitor.paid.${userId}`
  const client = useQueryClient()
  const [receipt, setReceipt] = useState(() => restore(key))
  function remember(next?: Receipt) {
    try {
      if (next) sessionStorage.setItem(key, JSON.stringify(next))
      else sessionStorage.removeItem(key)
      setReceipt(next)
      return true
    } catch {
      toast.error(
        t(
          'Cannot save the probe receipt in this tab. Check browser storage before continuing.'
        )
      )
      return false
    }
  }
  const mutation = useMutation({
    mutationFn: async ({
      confirmation,
    }: {
      confirmation: ProbeConfirmation
      replay: boolean
    }) =>
      requireServerSuccess(
        await triggerModelProbe(confirmation.probe, confirmation.idempotencyKey)
      ).data,
    retry: false,
    onError: (error, { replay }) => {
      const status = getServerErrorStatus(error)
      const inProgress =
        'A model probe run is already in progress. Please retry shortly.'
      const running = getServerErrorSources(error).some(
        (source) => source.message_key === inProgress
      )
      // A rejected first request was never sent upstream. A failed replay does
      // not resolve the outcome of the original request.
      if (!replay && (status === 409 || status === 400 || status === 403)) {
        remember()
      }
      if (running) toast.error(t(inProgress))
      else if (!handleConflict(error)) {
        handleServerError(error, t('Failed to run connectivity probe'))
      }
    },
    onSuccess: (data, { confirmation }) => {
      void resetMonitorStatus(client)
      if (data?.partial) {
        const next = {
          ...confirmation,
          results:
            data.results?.filter(
              (item): item is ProbeTargetResult => 'sent' in item
            ) ?? [],
        }
        if (!remember(next)) setReceipt(next)
        return
      }
      remember()
      const summary = summarizeProbeResult(data)
      toast.success(
        summary.hasCounts
          ? t('Probe finished: {{probed}} checked, {{up}} up, {{down}} down', {
              ...summary,
            })
          : t('Model connectivity probe completed')
      )
    },
  })
  return {
    receipt,
    isPending: mutation.isPending,
    run: (confirmation: ProbeConfirmation) => {
      if (!receipt && !mutation.isPending && remember(confirmation)) {
        mutation.mutate({ confirmation, replay: false })
      }
    },
    retry: () => {
      if (receipt && !receipt.results && !mutation.isPending) {
        mutation.mutate({ confirmation: receipt, replay: true })
      }
    },
    reviewed: () => remember(),
  }
}
