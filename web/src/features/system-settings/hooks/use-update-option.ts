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
import i18next from 'i18next'
import { useCallback, useState } from 'react'
import { toast } from 'sonner'

import { normalizeChatForSave } from '@/components/settings/live-chat'
import { siteAdminKeys } from '@/features/reseller/admin/api'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { adtySiteQueryKey, type AdtySite } from '@/lib/adty-site'
import { handleServerError } from '@/lib/handle-server-error'
import type { SecurityProof } from '@/lib/secure-verification-types'
import { requireServerSuccess } from '@/lib/server-error-message'
import { CHAT_FIELDS } from '@/lib/site-types'
import { STATUS_STORAGE_KEY } from '@/lib/status-query'
import { subsiteDocument } from '@/lib/subsite-document'

import { updateSystemOption } from '../api'
import {
  isSecurityBoundaryOptionKey,
  isSecurityProofRequiredError,
  isSecurityVerificationCancelledError,
  SecurityVerificationCancelledError,
} from '../lib/security-boundary-options'
import { ADTY_CHAT_OPTION } from '../site/adty-site-defaults'
import type {
  SystemOption,
  SystemOptionsResponse,
  UpdateOptionRequest,
  UpdateOptionResponse,
} from '../types'
import { useOptionVerification } from './option-verification-context'

const SENSITIVE_OPTION_KEY_PATTERN =
  /^(key|authorization)$|(token|secret|api_key|apikey|private_key|password|passwd|aliyun_access_key_id)$/i

function isSensitiveOptionKey(key: string): boolean {
  const trimmedKey = key.trim()
  if (trimmedKey === 'TurnstileSiteKey') {
    return false
  }
  // Match controller/option.go: public flags containing credential words
  // (such as PasswordRegisterEnabled) still belong in the options cache.
  return (
    SENSITIVE_OPTION_KEY_PATTERN.test(trimmedKey) || trimmedKey.endsWith('Key')
  )
}

export function upsertSystemOption(
  options: SystemOption[],
  key: string,
  value: string
): SystemOption[] {
  const index = options.findIndex((item) => item.key === key)
  if (index === -1) {
    return [...options, { key, value }]
  }
  if (options[index]?.value === value) {
    return options
  }
  const next = [...options]
  next[index] = { key, value }
  return next
}

// Configuration keys that require status refresh
const STATUS_RELATED_KEYS = new Set([
  'HeaderNavModules',
  'SidebarModulesAdmin',
  'Notice',
  'SystemName',
  'Logo',
  'Footer',
  'TurnstileCheckEnabled',
  'TurnstileSiteKey',
  'EmailVerificationEnabled',
  'RegisterEnabled',
  'PasswordLoginEnabled',
  'PasswordRegisterEnabled',
  'EmailDomainRestrictionEnabled',
  'EmailDomainWhitelist',
  'QuotaForNewUser',
  'adty_legal_setting.user_agreement',
  'adty_legal_setting.privacy_policy',
  'LogConsumeEnabled',
  'log_setting.user_export_enabled',
  'log_setting.max_range_days',
  'USDExchangeRate',
  'Price',
  'DisplayInCurrencyEnabled',
  'DisplayTokenStatEnabled',
  'general_setting.docs_link',
  'general_setting.quota_display_type',
  'general_setting.custom_currency_symbol',
  'general_setting.custom_currency_exchange_rate',
  'console_setting.announcements_enabled',
  'BatchUpdateEnabled',
  'TaskEnabled',
  'DataExportEnabled',
  'DataExportDefaultTime',
  'ServerAddress',
  'adty_site_setting.api_base_url',
  ADTY_CHAT_OPTION,
  'adty_bepusdt.enabled',
  'adty_bepusdt.base_url',
  'adty_bepusdt.secret',
  'adty_bepusdt.trade_types',
])

export type UpdateOptionVariables = UpdateOptionRequest & {
  silent?: boolean
  proofToken?: string
}

export type UseUpdateOptionOptions = {
  silent?: boolean
  requestOptionVerification?: (key: string) => Promise<SecurityProof | null>
}

export function useUpdateOption(options?: UseUpdateOptionOptions) {
  const queryClient = useQueryClient()
  const optionVerification = useOptionVerification()

  return useMutation({
    mutationFn: async (request: UpdateOptionVariables) => {
      const trimmedKey = request.key.trim()
      const requestVerification =
        options?.requestOptionVerification ??
        optionVerification?.requestOptionVerification

      let proofToken = request.proofToken
      if (!proofToken && isSecurityBoundaryOptionKey(trimmedKey)) {
        if (!requestVerification) {
          throw new Error(i18next.t('Additional verification required'))
        }
        const proof = await requestVerification(trimmedKey)
        if (!proof?.proof_token) {
          throw new SecurityVerificationCancelledError()
        }
        proofToken = proof.proof_token
      }

      const body: UpdateOptionRequest = {
        key: request.key,
        value: request.value,
      }
      if (request.expected_version !== undefined) {
        body.expected_version = request.expected_version
      }
      try {
        return requireServerSuccess(await updateSystemOption(body, proofToken))
      } catch (error) {
        if (
          !proofToken &&
          isSecurityProofRequiredError(error) &&
          requestVerification
        ) {
          const proof = await requestVerification(trimmedKey)
          if (!proof?.proof_token) {
            throw new SecurityVerificationCancelledError()
          }
          return requireServerSuccess(
            await updateSystemOption(body, proof.proof_token)
          )
        }
        throw error
      }
    },
    onSuccess: async (response, variables) => {
      // An older GET must not roll back the value or its version after a save.
      const stringValue = String(variables.value)
      const chat =
        variables.key === ADTY_CHAT_OPTION
          ? normalizeChatForSave(JSON.parse(stringValue))
          : undefined
      await Promise.all([
        queryClient.cancelQueries({ queryKey: ['system-options'] }),
        chat && queryClient.cancelQueries({ queryKey: adtySiteQueryKey }),
      ])
      if (chat) {
        queryClient.setQueryData<AdtySite | null>(adtySiteQueryKey, (site) => {
          // A null seed or a confirmed removal is not a main-site document.
          if (!site) return undefined
          const main =
            site.site_id === 0 ||
            (site.site_id === undefined && !subsiteDocument())
          return main ? { ...site, ...chat } : undefined
        })
      }
      setAuthQueryData<SystemOptionsResponse>(
        queryClient,
        ['system-options'],
        (current) => {
          if (!current || !Array.isArray(current.data)) return current
          let nextData = current.data
          if (chat) {
            // GET exposes the four fields and their version as separate options.
            nextData = upsertSystemOption(
              nextData,
              'SiteChatVersion',
              response.version ?? ''
            )
            for (const key of CHAT_FIELDS) {
              nextData = upsertSystemOption(
                nextData,
                `adty_site_setting.${key}`,
                chat[key]
              )
            }
          } else if (!isSensitiveOptionKey(variables.key)) {
            nextData = upsertSystemOption(nextData, variables.key, stringValue)
          }
          if (variables.key === 'GroupRatio' && response.version) {
            nextData = upsertSystemOption(
              nextData,
              'GroupRatioVersion',
              response.version
            )
          }
          if (variables.key === 'ResendApiKey' && stringValue.trim() !== '') {
            nextData = upsertSystemOption(
              nextData,
              'ResendKeyConfigured',
              'true'
            )
          }
          if (variables.key === 'TurnstileSecretKey') {
            nextData = upsertSystemOption(
              nextData,
              'TurnstileSecretConfigured',
              stringValue.trim() !== '' ? 'true' : 'false'
            )
          }
          if (variables.key === 'adty_bepusdt.secret') {
            nextData = upsertSystemOption(
              nextData,
              'BEpusdtSecretConfigured',
              stringValue.trim() !== '' ? 'true' : 'false'
            )
          }
          if (nextData === current.data) return current
          return { ...current, data: nextData }
        }
      )

      // Always refresh system-options
      // Mark the options stale for the next settings load without refetching
      // the active settings form. A refetch here replaces local drafts while
      // a multi-field form is still saving its remaining changes.
      queryClient.invalidateQueries({
        queryKey: ['system-options'],
        refetchType: 'none',
      })
      queryClient.invalidateQueries({ queryKey: ['adty-topup'] })
      if (
        variables.key === 'GroupRatio' ||
        variables.key === 'UserUsableGroups'
      ) {
        void queryClient.resetQueries({ queryKey: ['pricing'] })
        void queryClient.resetQueries({ queryKey: ['user-groups'] })
        void queryClient.invalidateQueries({ queryKey: ['groups'] })
      }

      if (
        variables.key.startsWith('adty_site_setting.') ||
        variables.key === 'MinTopUp' ||
        variables.key === 'ServerAddress'
      ) {
        queryClient.invalidateQueries({ queryKey: adtySiteQueryKey })
      }
      if (variables.key === 'ResendApiKey') {
        queryClient.invalidateQueries({ queryKey: siteAdminKeys.settings })
      }

      // If updating frontend-display-related config, also refresh status
      if (STATUS_RELATED_KEYS.has(variables.key)) {
        queryClient.invalidateQueries({ queryKey: ['status'] })
        try {
          window.localStorage.removeItem(STATUS_STORAGE_KEY)
        } catch {
          /* empty */
        }
      }
      if (variables.key === 'Notice') {
        queryClient.invalidateQueries({ queryKey: ['notice'] })
        queryClient.invalidateQueries({ queryKey: ['adty-notifications'] })
      }
      if (variables.key.startsWith('adty_legal_setting.')) {
        queryClient.invalidateQueries({ queryKey: ['legal'] })
      }

      if (!(variables.silent ?? options?.silent)) {
        toast.success(i18next.t('Setting updated successfully'))
      }
    },
    onError: (error: Error, variables) => {
      if (isSecurityVerificationCancelledError(error)) {
        return
      }
      if (!(variables.silent ?? options?.silent)) {
        handleServerError(error, i18next.t('Failed to update setting'))
      }
    },
  })
}

export type BatchUpdateOptionsResult = {
  succeeded: boolean
  savedKeys: string[]
  failedKey?: string
  error?: unknown
  cancelled?: boolean
}

export type BatchUpdateCallOptions = {
  successMessage?: string
  errorMessage?: string
  onItemSaved?: (
    entry: UpdateOptionRequest,
    response: UpdateOptionResponse
  ) => void
  throwOnError?: boolean
  notifyNoChanges?: boolean
}

export function useBatchUpdateOptions() {
  const updateOption = useUpdateOption({ silent: true })
  const [isPending, setIsPending] = useState(false)

  const updateBatch = useCallback(
    async (
      entries: UpdateOptionRequest[],
      options?: BatchUpdateCallOptions
    ): Promise<BatchUpdateOptionsResult> => {
      if (entries.length === 0) {
        if (options?.notifyNoChanges) {
          toast.info(i18next.t('No changes to save'))
        }
        return { succeeded: true, savedKeys: [] }
      }
      setIsPending(true)
      const savedKeys: string[] = []
      try {
        for (const entry of entries) {
          try {
            const response = await updateOption.mutateAsync({
              ...entry,
              silent: true,
            })
            savedKeys.push(entry.key)
            options?.onItemSaved?.(entry, response)
          } catch (error) {
            if (isSecurityVerificationCancelledError(error)) {
              return {
                succeeded: false,
                savedKeys,
                failedKey: entry.key,
                cancelled: true,
              }
            }
            handleServerError(
              error,
              options?.errorMessage ?? i18next.t('Failed to update setting')
            )
            if (options?.throwOnError) {
              throw error
            }
            return {
              succeeded: false,
              savedKeys,
              failedKey: entry.key,
              error,
            }
          }
        }
        toast.success(
          options?.successMessage ?? i18next.t('Setting updated successfully')
        )
        return { succeeded: true, savedKeys }
      } finally {
        setIsPending(false)
      }
    },
    [updateOption]
  )

  return {
    updateBatch,
    isPending: isPending || updateOption.isPending,
  }
}
