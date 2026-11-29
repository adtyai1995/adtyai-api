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
import { useCallback, useEffect, useMemo, useRef } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { useBatchUpdateOptions } from '../hooks/use-update-option'
import {
  formatJsonForTextarea,
  normalizeJsonString,
  validateJsonString,
} from '../models/utils'
import { GroupRatioForm } from './group-ratio-form'

type GroupFormValues = {
  GroupRatio: string
  UserUsableGroups: string
}

function createGroupSchema(t: (key: string) => string) {
  const jsonField = z.string().superRefine((value, ctx) => {
    const result = validateJsonString(value)
    if (!result.valid) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message: t(result.message ?? 'Invalid JSON'),
      })
    }
  })
  return z.object({
    GroupRatio: jsonField,
    UserUsableGroups: jsonField,
  })
}

function formatGroupValues(values: GroupFormValues): GroupFormValues {
  return {
    GroupRatio: formatJsonForTextarea(values.GroupRatio),
    UserUsableGroups: formatJsonForTextarea(values.UserUsableGroups),
  }
}

export function GroupPricingSection(props: {
  groupDefaults: GroupFormValues
}) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const groupSchema = useMemo(() => createGroupSchema(t), [t])

  const normalizedRef = useRef({
    GroupRatio: normalizeJsonString(props.groupDefaults.GroupRatio),
    UserUsableGroups: normalizeJsonString(props.groupDefaults.UserUsableGroups),
  })
  const serializedRef = useRef(JSON.stringify(normalizedRef.current))
  const formattedDefaultsRef = useRef<GroupFormValues>(
    formatGroupValues(props.groupDefaults)
  )

  const groupForm = useForm<GroupFormValues>({
    resolver: zodResolver(groupSchema),
    mode: 'onChange',
    defaultValues: formattedDefaultsRef.current,
  })

  useEffect(() => {
    const nextNormalized = {
      GroupRatio: normalizeJsonString(props.groupDefaults.GroupRatio),
      UserUsableGroups: normalizeJsonString(
        props.groupDefaults.UserUsableGroups
      ),
    }
    const serialized = JSON.stringify(nextNormalized)
    if (serialized === serializedRef.current) return
    normalizedRef.current = nextNormalized
    serializedRef.current = serialized

    const nextFormatted = formatGroupValues(props.groupDefaults)
    formattedDefaultsRef.current = nextFormatted
    groupForm.reset(nextFormatted, { keepDirtyValues: true })
  }, [props.groupDefaults, groupForm])

  const saveGroupRatios = useCallback(
    async (values: GroupFormValues) => {
      const normalized = {
        GroupRatio: normalizeJsonString(values.GroupRatio),
        UserUsableGroups: normalizeJsonString(values.UserUsableGroups),
      }
      const updates = (
        Object.keys(normalized) as Array<keyof typeof normalized>
      ).filter((key) => normalized[key] !== normalizedRef.current[key])

      const { succeeded } = await updateBatch(
        updates.map((key) => ({ key, value: normalized[key] })),
        {
          onItemSaved: (entry) => {
            const key = entry.key as keyof typeof normalized
            normalizedRef.current = {
              ...normalizedRef.current,
              [key]: normalized[key],
            }
            serializedRef.current = JSON.stringify(normalizedRef.current)
            formattedDefaultsRef.current = {
              ...formattedDefaultsRef.current,
              [key]: values[key],
            }
            groupForm.reset(formattedDefaultsRef.current, {
              keepValues: true,
              keepFieldsRef: true,
              keepErrors: true,
            })
          },
        }
      )
      if (!succeeded) return
      const nextDefaults = formatGroupValues({
        ...formattedDefaultsRef.current,
        ...values,
      })
      formattedDefaultsRef.current = nextDefaults
      groupForm.reset(nextDefaults, {
        keepFieldsRef: true,
        keepErrors: true,
      })
    },
    [groupForm, updateBatch]
  )

  return (
    <div aria-label={t('Group Pricing')} className='min-w-0'>
      <GroupRatioForm
        form={groupForm}
        onSave={saveGroupRatios}
        isSaving={isPending}
      />
    </div>
  )
}
