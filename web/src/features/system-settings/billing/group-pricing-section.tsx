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
import { RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { getServerErrorStatus } from '@/lib/server-error-message'

import { getOptionValue, useSystemOptions } from '../hooks/use-system-options'
import { useBatchUpdateOptions } from '../hooks/use-update-option'
import type { UpdateOptionRequest } from '../types'
import {
  buildGroupPricingRows,
  groupPricingSchema,
  type GroupFormValues,
} from './group-pricing-rows'
import { GroupRatioForm } from './group-ratio-form'

const emptySettings = {
  GroupRatio: '',
  UserUsableGroups: '',
  GroupRatioVersion: '',
}
type GroupSettings = typeof emptySettings

function formValues(settings: GroupSettings): GroupFormValues {
  return {
    rows: buildGroupPricingRows(settings.GroupRatio, settings.UserUsableGroups),
  }
}

export function GroupPricingSection() {
  const { t } = useTranslation()
  const display = useGroupDisplay()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const { data, refetch, isFetching } = useSystemOptions()
  const settings = getOptionValue(data?.data, emptySettings)
  const [conflict, setConflict] = useState(false)
  const [confirmation, setConfirmation] = useState<{
    draft: GroupFormValues
    groups: string[]
  }>()
  const baseline = useRef(settings)
  const form = useForm<GroupFormValues>({
    resolver: zodResolver(groupPricingSchema),
    defaultValues: formValues(settings),
    mode: 'onChange',
  })
  const dirty = form.formState.isDirty
  const { GroupRatio, GroupRatioVersion, UserUsableGroups } = settings
  useEffect(() => {
    // A refreshed option must never lend its version to an older draft.
    if (dirty || isPending) return
    baseline.current = { GroupRatio, GroupRatioVersion, UserUsableGroups }
    form.reset(formValues(baseline.current))
  }, [GroupRatio, GroupRatioVersion, UserUsableGroups, dirty, isPending, form])

  async function reload() {
    const { data, isSuccess } = await refetch()
    if (!isSuccess) return
    baseline.current = getOptionValue(data.data, emptySettings)
    form.reset(formValues(baseline.current))
    setConflict(false)
  }

  async function save(draft: GroupFormValues) {
    const { rows } = draft
    const saved = new Map(
      formValues(baseline.current).rows.map((row) => [row.id, row])
    )
    const updates: UpdateOptionRequest[] = []
    if (
      rows.some((row) => Number(saved.get(row.id)?.ratio) !== Number(row.ratio))
    ) {
      updates.push({
        key: 'GroupRatio',
        value: JSON.stringify(
          Object.fromEntries(rows.map((row) => [row.id, Number(row.ratio)]))
        ),
        expected_version: baseline.current.GroupRatioVersion,
      })
    }
    if (
      rows.some(
        (row) => (saved.get(row.id)?.description ?? '') !== row.description
      )
    ) {
      updates.push({
        key: 'UserUsableGroups',
        value: JSON.stringify(
          Object.fromEntries(rows.map((row) => [row.id, row.description]))
        ),
      })
    }
    const result = await updateBatch(updates, {
      onItemSaved: (entry, response) => {
        if (entry.key === 'GroupRatio') {
          baseline.current = {
            ...baseline.current,
            GroupRatio: String(entry.value),
            GroupRatioVersion: response.version ?? '',
          }
        } else {
          baseline.current = {
            ...baseline.current,
            UserUsableGroups: String(entry.value),
          }
        }
      },
    })
    if (result.succeeded) form.reset(formValues(baseline.current))
    else if (getServerErrorStatus(result.error) === 409) setConflict(true)
  }

  async function submit(draft: GroupFormValues) {
    if (conflict || isPending) return
    const free = new Set(
      formValues(baseline.current)
        .rows.filter((row) => Number(row.ratio) === 0)
        .map((row) => row.id)
    )
    const groups = draft.rows
      .filter((row) => !free.has(row.id) && Number(row.ratio) === 0)
      .map((row) => {
        const name = display.name(row.id)
        return name === '—' ? row.id : name
      })
    if (groups.length) setConfirmation({ draft, groups })
    else await save(draft)
  }

  return (
    <div aria-label={t('Group Pricing')} className='min-w-0 space-y-4'>
      {conflict && (
        <Alert variant='destructive'>
          <AlertDescription className='flex flex-wrap items-center justify-between gap-2'>
            {t(
              'Pricing has changed. Reload to discard this draft and review the latest prices.'
            )}
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={isFetching}
              onClick={() => void reload()}
            >
              <RefreshCw data-icon='inline-start' />
              {t('Reload pricing')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      <GroupRatioForm
        form={form}
        onSave={submit}
        isSaving={isPending}
        conflict={conflict}
      />
      <ConfirmDialog
        open={!!confirmation}
        onOpenChange={(open) => {
          if (!open) setConfirmation(undefined)
        }}
        title={t('Set group pricing to zero?')}
        desc={t(
          'New requests in these groups will be free for personal and team keys: {{groups}}',
          { groups: confirmation?.groups.join(', ') }
        )}
        confirmText={t('Set to free')}
        destructive
        handleConfirm={() => {
          if (!confirmation) return
          setConfirmation(undefined)
          void save(confirmation.draft)
        }}
      />
    </div>
  )
}
