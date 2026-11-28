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
import { type RefObject, useCallback, useEffect } from 'react'
import type { SubmitErrorHandler, UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'

import { ERROR_MESSAGES } from '../../constants'
import {
  findMissingModelsInMapping,
  formatModelsArray,
  hasModelConfigChanged,
  parseModelsString,
  validateModelMappingJson,
  type ChannelFormValues,
} from '../../lib'
import {
  getChannelConfigurationSection,
  type ChannelConfigurationSection,
  type ChannelProviderTarget,
} from '../../lib/channel-configuration'
import {
  collectInvalidStatusCodeEntries,
  collectNewDisallowedStatusCodeRedirects,
} from '../../lib/status-code-risk-guard'
import type { MissingModelsAction } from '../dialogs/missing-models-confirmation-dialog'
import { SENSITIVE_FORM_FIELDS } from './channel-mutate-helpers'

type UseChannelMutateSubmitParams = {
  form: UseFormReturn<ChannelFormValues>
  channelFormRef: RefObject<HTMLFormElement | null>
  isEditing: boolean
  hasChannelData: boolean
  providerTarget: ChannelProviderTarget | null
  canCreate: boolean
  canWrite: boolean
  sensitiveLocked: boolean
  configurationSection: ChannelConfigurationSection
  showProviderPicker: boolean
  pendingErrorFocus: string | null
  clearPendingErrorFocus: () => void
  focusFieldError: (section: ChannelConfigurationSection, field: string) => void
  initialModelsRef: RefObject<string[]>
  initialModelMappingRef: RefObject<string>
  initialStatusCodeMappingRef: RefObject<string>
  confirmStatusCodeRisk: (detailItems: string[]) => Promise<boolean>
  confirmMissingModelMappings: (
    missingModels: string[]
  ) => Promise<MissingModelsAction>
  mutateAsync: (input: {
    data: ChannelFormValues
    requiresSensitiveWrite: boolean
  }) => Promise<string>
}

export function useChannelMutateSubmit(params: UseChannelMutateSubmitParams) {
  const {
    form,
    channelFormRef,
    isEditing,
    hasChannelData,
    providerTarget,
    canCreate,
    canWrite,
    sensitiveLocked,
    configurationSection,
    showProviderPicker,
    pendingErrorFocus,
    clearPendingErrorFocus,
    focusFieldError,
    initialModelsRef,
    initialModelMappingRef,
    initialStatusCodeMappingRef,
    confirmStatusCodeRisk,
    confirmMissingModelMappings,
    mutateAsync,
  } = params

  const { t } = useTranslation()

  const onSubmit = useCallback(
    async (data: ChannelFormValues) => {
      if (isEditing && !hasChannelData) return
      if (isEditing ? !canWrite : !providerTarget || !canCreate) return
      // Validate key is required when creating
      if (!isEditing && !data.key?.trim()) {
        form.setError('key', {
          type: 'manual',
          message: ERROR_MESSAGES.REQUIRED_KEY,
        })
        focusFieldError('connection', 'key')
        return
      }

      const dirtyFields = form.formState.dirtyFields as Partial<
        Record<keyof ChannelFormValues, unknown>
      >
      const hasSensitiveChanges =
        isEditing &&
        SENSITIVE_FORM_FIELDS.some((field) => Boolean(dirtyFields[field]))
      if (sensitiveLocked && hasSensitiveChanges) {
        toast.error(
          t('You do not have permission to edit sensitive channel settings.')
        )
        return
      }

      // Validate status_code_mapping entries
      if (data.status_code_mapping?.trim()) {
        const invalidEntries = collectInvalidStatusCodeEntries(
          data.status_code_mapping
        )
        if (invalidEntries.length > 0) {
          const message = t(
            'Invalid status code mapping entries: {{entries}}',
            {
              entries: invalidEntries.join(', '),
            }
          )
          form.setError('status_code_mapping', { type: 'manual', message })
          focusFieldError('request', 'status_code_mapping')
          toast.error(message)
          return
        }

        const riskyRedirects = collectNewDisallowedStatusCodeRedirects(
          initialStatusCodeMappingRef.current,
          data.status_code_mapping
        )
        if (riskyRedirects.length > 0) {
          const confirmed = await confirmStatusCodeRisk(riskyRedirects)
          if (!confirmed) return
        }
      }

      // Validate model_mapping JSON format
      const hasModelMapping =
        typeof data.model_mapping === 'string' &&
        data.model_mapping.trim() !== ''
      const modelMappingValue = data.model_mapping || ''

      if (hasModelMapping) {
        const validation = validateModelMappingJson(modelMappingValue)
        if (!validation.valid) {
          form.setError('model_mapping', {
            type: 'manual',
            message: t(validation.error || 'Invalid model mapping'),
          })
          focusFieldError('routing', 'model_mapping')
          handleServerError(
            validation,
            t(validation.error || 'Invalid model mapping')
          )
          return
        }
      }

      // Normalize models array
      const normalizedModels = parseModelsString(data.models || '')
      let submitData = data

      // Check for missing models in model_mapping
      if (hasModelMapping) {
        const missingModels = findMissingModelsInMapping(
          modelMappingValue,
          normalizedModels
        )

        const shouldPromptMissing =
          missingModels.length > 0 &&
          hasModelConfigChanged(
            normalizedModels,
            data.model_mapping || '',
            initialModelsRef.current,
            initialModelMappingRef.current
          )

        if (shouldPromptMissing) {
          const confirmAction = await confirmMissingModelMappings(missingModels)
          if (confirmAction === 'cancel') {
            return
          }
          if (confirmAction === 'add') {
            const updatedModels = [
              ...new Set([...normalizedModels, ...missingModels]),
            ]
            const nextModelsValue = formatModelsArray(updatedModels)
            submitData = { ...data, models: nextModelsValue }
            form.setValue('models', nextModelsValue)
          }
        }
      }

      try {
        await mutateAsync({
          data: submitData,
          requiresSensitiveWrite: hasSensitiveChanges,
        })
      } catch {
        // The mutation reports the server error; keep the draft open for correction.
      }
    },
    [
      isEditing,
      hasChannelData,
      providerTarget,
      canCreate,
      canWrite,
      sensitiveLocked,
      form,
      focusFieldError,
      initialModelsRef,
      initialModelMappingRef,
      initialStatusCodeMappingRef,
      confirmMissingModelMappings,
      confirmStatusCodeRisk,
      mutateAsync,
      t,
    ]
  )

  const onInvalid: SubmitErrorHandler<ChannelFormValues> = useCallback(
    (errors) => {
      const field = Object.keys(errors)[0]
      if (field) {
        focusFieldError(getChannelConfigurationSection(field), field)
      }
      toast.error(t('Please fix the highlighted fields before saving'))
    },
    [focusFieldError, t]
  )

  useEffect(() => {
    if (!pendingErrorFocus || showProviderPicker) return
    const frame = window.requestAnimationFrame(() => {
      const panel = channelFormRef.current?.querySelector(
        '[role="tabpanel"]:not([hidden])'
      )
      const invalid = panel?.querySelector<HTMLElement>('[aria-invalid="true"]')
      const item = invalid?.closest<HTMLElement>('[data-slot="form-item"]')
      const controls =
        'input:not([type="hidden"]), textarea, button, [contenteditable="true"], [tabindex]:not([tabindex="-1"])'
      const focusTarget = invalid?.matches(controls)
        ? invalid
        : item?.querySelector<HTMLElement>(controls)
      item?.scrollIntoView({ block: 'center', behavior: 'smooth' })
      focusTarget?.focus({ preventScroll: true })
      clearPendingErrorFocus()
    })
    return () => window.cancelAnimationFrame(frame)
  }, [
    channelFormRef,
    pendingErrorFocus,
    configurationSection,
    showProviderPicker,
    clearPendingErrorFocus,
  ])

  return {
    onSubmit,
    onInvalid,
  }
}
