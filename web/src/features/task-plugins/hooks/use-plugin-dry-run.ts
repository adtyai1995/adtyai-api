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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { useSecureVerification } from '@/features/auth/secure-verification'

import { dryRunTaskPlugin } from '../api'

type RequestVerificationFn = ReturnType<
  typeof useSecureVerification
>['requestVerification']

export function usePluginDryRun(
  pluginKey: string,
  requestVerification: RequestVerificationFn
) {
  const { t } = useTranslation()
  const [hook, setHook] = useState('buildSubmitRequest')
  const [args, setArgs] = useState('[{}]')
  const [output, setOutput] = useState('')
  const mutation = useMutation({
    meta: { errorToast: false },
    mutationFn: async () => {
      const parsed = JSON.parse(args) as unknown
      if (!Array.isArray(parsed)) {
        throw new Error(t('Arguments must be a JSON array'))
      }
      const memberSeparator = hook.indexOf('.')
      const proof = await requestVerification({
        scope: 'task_plugin.write',
        context: { action: 'dryrun', key: pluginKey },
        title: t('Confirm it is you'),
        description: t(
          'Running a task plugin dry run requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return { cancelled: true as const }
      const value = await dryRunTaskPlugin(
        pluginKey,
        {
          hook: memberSeparator < 0 ? hook : hook.slice(0, memberSeparator),
          member:
            memberSeparator < 0 ? undefined : hook.slice(memberSeparator + 1),
          args: parsed,
        },
        proof.proof_token
      )
      return { cancelled: false as const, value }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      setOutput(JSON.stringify(outcome.value, null, 2))
    },
    onError: (error) =>
      setOutput(JSON.stringify({ error: error.message }, null, 2)),
  })

  return {
    hook,
    setHook,
    args,
    setArgs,
    output,
    isPending: mutation.isPending,
    run: () => mutation.mutate(),
  }
}

export type PluginDryRunState = ReturnType<typeof usePluginDryRun>
