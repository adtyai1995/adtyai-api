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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm, type SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { getUserGroups, getUserModels } from '@/lib/api'
import dayjs, { SHANGHAI_UTC_OFFSET_MINUTES } from '@/lib/dayjs'
import { groupQuote } from '@/lib/group-quote'
import { handleServerError } from '@/lib/handle-server-error'
import {
  requireServerSuccess,
  translateServerText,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { createApiKey, getApiKey, updateApiKey } from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  getApiKeyFormDefaultValues,
  getApiKeyFormSchema,
  transformApiKeyToFormDefaults,
  transformFormDataToPayload,
  type ApiKeyFormValues,
} from '../lib'
import type { ApiKey } from '../types'
import type { ApiKeyGroupOption } from './api-key-group-combobox'
import { useApiKeys } from './api-keys-provider'
import { ApiKeyAdvancedSection } from './mutate-drawer/api-key-advanced-section'
import { ApiKeyBasicSection } from './mutate-drawer/api-key-basic-section'
import { ApiKeyQuotaSection } from './mutate-drawer/api-key-quota-section'

const MAX_BATCH_CREATE_COUNT = 20

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ApiKey
  initialGroup?: string
}

function isAbortError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const candidate = error as { name?: unknown; code?: unknown }
  return (
    candidate.name === 'AbortError' ||
    candidate.name === 'CanceledError' ||
    candidate.code === 'ERR_CANCELED'
  )
}

export function ApiKeysMutateDrawer({
  open,
  onOpenChange,
  currentRow,
  initialGroup,
}: ApiKeyMutateDrawerProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const groupDisplay = useGroupDisplay()
  const isUpdate = !!currentRow
  const currentRowId = currentRow?.id
  const { triggerRefresh } = useApiKeys()
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [initializedTarget, setInitializedTarget] = useState<string | null>(
    null
  )
  const [initializedQuota, setInitializedQuota] = useState<
    { remain_quota: number; unlimited_quota: boolean } | undefined
  >(undefined)
  const previousRowIdRef = useRef<number | undefined>(currentRowId)
  const submitAbortRef = useRef<AbortController | null>(null)

  // Fetch models
  const { data: modelsData } = useAuthQuery({
    queryKey: ['user-models', userId],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled: open && Boolean(userId),
    staleTime: 0,
  })

  // Fetch groups
  const {
    data: groupsData,
    isFetched: groupsFetched,
    isFetching: groupsFetching,
    isError: groupsError,
    refetch: refetchGroups,
  } = useAuthQuery({
    queryKey: ['user-groups', userId],
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getUserGroups(signal)),
    enabled: open && Boolean(userId),
    staleTime: 0,
  })

  const {
    data: apiKeyData,
    isFetched: apiKeyFetched,
    isFetching: apiKeyFetching,
    isError: apiKeyError,
    refetch: refetchApiKey,
  } = useAuthQuery({
    queryKey: ['api-key', userId, currentRowId],
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getApiKey(currentRowId ?? 0, signal)),
    enabled: open && isUpdate && currentRowId !== undefined && Boolean(userId),
    staleTime: 0,
  })

  const models = modelsData?.data || []
  const teamKey =
    groupsData?.price_scope === 'team' ||
    Boolean((apiKeyData?.data ?? currentRow)?.team_id)
  const groups = useMemo<ApiKeyGroupOption[]>(() => {
    return Object.entries(groupsData?.data || {})
      .filter(([key]) => key.trim() !== '' && key !== 'auto')
      .sort(([a], [b]) => groupDisplay.compare(a, b))
      .map(([key, info]) => ({
        value: key,
        label: groupDisplay.name(key),
        desc:
          groupDisplay.desc(key) ||
          (info.desc ? translateServerText(t, info.desc) : ''),
        ratio: groupQuote(groupsData, key, teamKey),
      }))
  }, [groupsData, t, groupDisplay, teamKey])
  const defaultConcreteGroup = useMemo(
    () =>
      groups.find((group) => group.value === 'default')?.value ??
      groups[0]?.value ??
      '',
    [groups]
  )
  const requestedGroup = initialGroup?.trim()
  const preferredCreateGroup = requestedGroup || defaultConcreteGroup
  const schema = useMemo(() => getApiKeyFormSchema(t), [t])

  const form = useForm<ApiKeyFormValues>({
    resolver: zodResolver(schema),
    defaultValues: getApiKeyFormDefaultValues(preferredCreateGroup),
  })

  // Abort any in-flight batch creation on unmount or drawer close
  useEffect(() => {
    if (!open) {
      submitAbortRef.current?.abort()
      submitAbortRef.current = null
      setIsSubmitting(false)
    }
  }, [open])

  useEffect(
    () => () => {
      submitAbortRef.current?.abort()
      submitAbortRef.current = null
    },
    []
  )

  useEffect(() => {
    if (previousRowIdRef.current !== currentRowId) {
      if (previousRowIdRef.current !== undefined) {
        queryClient.removeQueries({
          queryKey: ['api-key', userId, previousRowIdRef.current],
        })
      }
      previousRowIdRef.current = currentRowId
      setInitializedTarget(null)
      setInitializedQuota(undefined)
    }
  }, [currentRowId, queryClient, userId])

  // Load existing data when updating
  useEffect(() => {
    if (!open) {
      queryClient.removeQueries({ queryKey: ['api-key', userId] })
      form.reset(getApiKeyFormDefaultValues(defaultConcreteGroup))
      setInitializedTarget(null)
      setInitializedQuota(undefined)
      return
    }
    if (!groupsFetched || groupsFetching || groupsError) {
      return
    }
    if (isUpdate && (!apiKeyFetched || apiKeyFetching)) return

    const target =
      isUpdate && currentRow
        ? `update:${currentRow.id}`
        : `create:${preferredCreateGroup}`
    if (initializedTarget === target) return
    if (isUpdate && currentRow) {
      if (apiKeyData?.success && apiKeyData.data) {
        const defaults = transformApiKeyToFormDefaults(
          apiKeyData.data,
          defaultConcreteGroup
        )
        if (!groups.some((group) => group.value === defaults.group)) {
          defaults.group = defaultConcreteGroup
        }
        form.reset(defaults)
        setInitializedQuota({
          remain_quota: apiKeyData.data.remain_quota,
          unlimited_quota: apiKeyData.data.unlimited_quota,
        })
        setInitializedTarget(target)
      }
    } else {
      form.reset(getApiKeyFormDefaultValues(preferredCreateGroup))
      setInitializedQuota(undefined)
      setInitializedTarget(target)
    }
  }, [
    open,
    isUpdate,
    currentRow,
    form,
    groups,
    defaultConcreteGroup,
    preferredCreateGroup,
    groupsFetched,
    groupsFetching,
    groupsError,
    apiKeyData,
    apiKeyFetched,
    apiKeyFetching,
    initializedTarget,
    queryClient,
    userId,
  ])

  const formTarget =
    isUpdate && currentRow
      ? `update:${currentRow.id}`
      : `create:${preferredCreateGroup}`
  const isFormInitialized = initializedTarget === formTarget && !groupsError
  const selectedGroup = form.watch('group')
  const groupAvailable = groups.some((group) => group.value === selectedGroup)

  // A stale link must never turn into a request for the default group.
  useEffect(() => {
    if (!isFormInitialized) return
    if (groupAvailable) {
      if (form.getFieldState('group').error?.type === 'unavailable') {
        form.clearErrors('group')
      }
    } else if (requestedGroup && !isUpdate) {
      form.setError('group', {
        type: 'unavailable',
        message: t('Group {{group}} is unavailable or unauthorized', {
          group: selectedGroup || requestedGroup,
        }),
      })
    } else if (defaultConcreteGroup) {
      form.setValue('group', defaultConcreteGroup, { shouldValidate: true })
    }
  }, [
    isFormInitialized,
    groupAvailable,
    defaultConcreteGroup,
    isUpdate,
    requestedGroup,
    selectedGroup,
    form,
    t,
  ])

  const onSubmit = async (data: ApiKeyFormValues) => {
    if (
      !isFormInitialized ||
      !groups.some((group) => group.value === data.group)
    ) {
      return
    }
    submitAbortRef.current?.abort()
    const controller = new AbortController()
    submitAbortRef.current = controller
    setIsSubmitting(true)
    try {
      const freshQuotaBaseline =
        initializedQuota ??
        (apiKeyData?.data
          ? {
              remain_quota: apiKeyData.data.remain_quota,
              unlimited_quota: apiKeyData.data.unlimited_quota,
            }
          : undefined)
      const basePayload = transformFormDataToPayload(
        data,
        isUpdate && currentRow ? freshQuotaBaseline : undefined
      )

      if (isUpdate && currentRow) {
        const result = await updateApiKey({
          ...basePayload,
          id: currentRow.id,
        })
        if (controller.signal.aborted) return
        if (result.success) {
          toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
          onOpenChange(false)
          triggerRefresh()
        } else {
          handleServerError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        // Create mode - handle batch creation with abort support
        const count = Math.min(
          MAX_BATCH_CREATE_COUNT,
          Math.max(1, Math.trunc(data.tokenCount || 1))
        )
        let successCount = 0

        for (let i = 0; i < count; i++) {
          if (controller.signal.aborted) break
          const result = await createApiKey(
            {
              ...basePayload,
              name:
                i === 0 && data.name
                  ? data.name
                  : `${data.name || 'default'}-${Math.random().toString(36).slice(2, 8)}`,
            },
            controller.signal
          )
          if (controller.signal.aborted) break
          if (result.success) {
            successCount++
          } else {
            handleServerError(result, t(ERROR_MESSAGES.CREATE_FAILED))
            break
          }
        }

        if (successCount > 0) {
          toast.success(
            t('Successfully created {{count}} API Key(s)', {
              count: successCount,
            })
          )
          if (!controller.signal.aborted) {
            onOpenChange(false)
          }
          triggerRefresh()
        }
      }
    } catch (error) {
      if (controller.signal.aborted || isAbortError(error)) return
      handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      if (submitAbortRef.current === controller) {
        submitAbortRef.current = null
        setIsSubmitting(false)
      }
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = (errors) => {
    if (errors.model_limits || errors.allow_ips) {
      setAdvancedOpen(true)
    }
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', null)
      return
    }

    const next = dayjs()
      .utcOffset(SHANGHAI_UTC_OFFSET_MINUTES)
      .add(months, 'month')
      .add(days, 'day')
      .add(hours, 'hour')
      .toDate()

    form.setValue('expired_time', next)
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        className={sideDrawerContentClassName('max-w-none sm:!max-w-[620px]')}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {isUpdate ? t('Update API Key') : t('Create API Key')} ·{' '}
            {teamKey ? t('Team Key') : t('Personal Key')}
          </SheetTitle>
          <SheetDescription>
            {isUpdate
              ? t('Update the API key by providing necessary info.')
              : t('Add a new API key by providing necessary info.')}
          </SheetDescription>
        </SheetHeader>
        {groupsError && (
          <ErrorState
            className='min-h-40'
            title={t('Failed to load')}
            onRetry={() => void refetchGroups()}
          />
        )}
        {isUpdate && apiKeyError && (
          <ErrorState
            className='min-h-40'
            title={t('Failed to load')}
            onRetry={() => void refetchApiKey()}
          />
        )}
        {teamKey &&
          groupsData &&
          groupsData.price_scope !== 'team' &&
          !groupsData.team_group_ratio && (
            <p className='text-muted-foreground px-4 text-sm'>
              {t('Team pricing is unavailable.')}
            </p>
          )}
        <Form {...form}>
          <form
            id='api-key-form'
            onSubmit={form.handleSubmit(onSubmit, onInvalid)}
            aria-busy={!isFormInitialized}
            inert={!isFormInitialized || isSubmitting ? true : undefined}
            className={sideDrawerFormClassName('gap-5')}
          >
            <ApiKeyBasicSection
              form={form}
              groups={groups}
              isUpdate={isUpdate}
              onSetExpiry={handleSetExpiry}
            />
            <ApiKeyQuotaSection form={form} />
            <ApiKeyAdvancedSection
              form={form}
              models={models}
              open={advancedOpen}
              onOpenChange={setAdvancedOpen}
            />
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={<Button variant='outline' className='w-full sm:w-auto' />}
          >
            {t('Close')}
          </SheetClose>
          <Button
            variant='brand'
            type='button'
            onClick={form.handleSubmit(onSubmit, onInvalid)}
            disabled={!isFormInitialized || !groupAvailable || isSubmitting}
            className='w-full sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : t('Save changes')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
