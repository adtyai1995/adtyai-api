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
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { previewUpstreamDiff, syncUpstream } from '../../api'
import type {
  MetadataSyncCandidate,
  MetadataSyncField,
  MetadataSyncPreview,
  MetadataSyncSelection,
  SyncLocale,
} from '../../types'
import {
  SYNC_WIZARD_PAGE_SIZE,
  SYNC_WIZARD_STEPS,
  isMetadataSyncable,
  metadataSyncPermissions,
} from './sync-wizard-helpers'
import {
  SyncConfirmChangesStep,
  SyncPreviewFieldsStep,
  SyncResultsStep,
  SyncSelectModelsStep,
} from './sync-wizard-steps'

export function SyncWizardDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const currentUser = useAuthStore((state) => state.auth.user)
  const [locale, setLocale] = useState<SyncLocale>('zh')
  const [preview, setPreview] = useState<MetadataSyncPreview | null>(null)
  const [scope, setScope] = useState('site')
  const [search, setSearch] = useState('')
  const [onlySyncable, setOnlySyncable] = useState(false)
  const [step, setStep] = useState(0)
  const [page, setPage] = useState(0)
  const [selection, setSelection] = useState<
    Record<string, MetadataSyncField[]>
  >({})

  const load = useMutation({
    onMutate: () => {
      setPreview(null)
      setSelection({})
      setStep(0)
      setPage(0)
    },
    mutationFn: async () => {
      if (
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.MODEL_READ
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const response = await previewUpstreamDiff({ locale })
      if (!response.success || !response.data) {
        throw createServerError(response, t('Failed to preview metadata'))
      }
      return response.data
    },
    onSuccess: (data) => {
      setPreview(data)
    },
    onError: (error) => handleServerError(error),
  })

  const apply = useMutation({
    mutationFn: async (selections: MetadataSyncSelection[]) => {
      if (!preview) throw new Error(t('Preview metadata first'))
      const user = useAuthStore.getState().auth.user
      if (
        !metadataSyncPermissions(selections, preview.candidates).every(
          (permission) => canAdmin(user, permission)
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const response = await syncUpstream({
        locale: preview.source.locale,
        source_version: preview.source.version,
        selections,
      })
      if (!response.success || !response.data) {
        throw createServerError(response, t('Metadata sync failed'))
      }
      return response.data
    },
    onSuccess: async () => {
      await Promise.all(
        ['models', 'vendors', 'pricing'].map((key) =>
          queryClient.invalidateQueries({ queryKey: [key] })
        )
      )
      setStep(3)
    },
    onError: (error) => handleServerError(error),
  })

  useEffect(() => {
    if (props.open) {
      setPreview(null)
      setSelection({})
      setStep(0)
      setSearch('')
      setPage(0)
      setScope('site')
      setOnlySyncable(false)
      load.reset()
      apply.reset()
    }
    // Reset only when the dialog opens; mutation objects change on each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.open])

  const filteredCandidates = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return (preview?.candidates ?? []).filter(
      (item) =>
        (scope === 'catalog' || item.scope === 'site') &&
        item.model_name.toLowerCase().includes(keyword)
    )
  }, [preview, scope, search])

  const syncableCandidates = useMemo(
    () => filteredCandidates.filter(isMetadataSyncable),
    [filteredCandidates]
  )

  const candidates = useMemo(
    () =>
      onlySyncable
        ? syncableCandidates
        : [
            ...syncableCandidates,
            ...filteredCandidates.filter((item) => !isMetadataSyncable(item)),
          ],
    [filteredCandidates, syncableCandidates, onlySyncable]
  )

  const visibleNames = useMemo(
    () => new Set(candidates.map((item) => item.model_name)),
    [candidates]
  )
  const pageCount = Math.max(
    1,
    Math.ceil(candidates.length / SYNC_WIZARD_PAGE_SIZE)
  )
  const currentPage = Math.min(page, pageCount - 1)
  const pageCandidates = candidates.slice(
    currentPage * SYNC_WIZARD_PAGE_SIZE,
    (currentPage + 1) * SYNC_WIZARD_PAGE_SIZE
  )
  const pageSyncable = pageCandidates.filter(isMetadataSyncable)
  const pageSelectedCount = pageSyncable.filter((item) =>
    Object.hasOwn(selection, item.model_name)
  ).length

  const selected = useMemo(
    () =>
      (preview?.candidates ?? []).filter((item) =>
        Object.hasOwn(selection, item.model_name)
      ),
    [preview, selection]
  )
  const hiddenSelectedCount = selected.filter(
    (item) => !visibleNames.has(item.model_name)
  ).length
  const selectedExistingModels = selected.filter(
    (item) => item.kind === 'update'
  )
  const changedFieldCount = selectedExistingModels.reduce(
    (total, item) => total + item.fields.length,
    0
  )
  const selectedFieldCount = selectedExistingModels.reduce(
    (total, item) => total + (selection[item.model_name]?.length ?? 0),
    0
  )
  const updates: MetadataSyncSelection[] = selected
    .filter(
      (item) =>
        item.kind === 'create' || (selection[item.model_name]?.length ?? 0) > 0
    )
    .map((item) => ({
      model_name: item.model_name,
      record_version: item.record_version,
      create: item.kind === 'create',
      fields:
        item.kind === 'create'
          ? item.fields.map((field) => field.field)
          : (selection[item.model_name] ?? []),
    }))
  const vendors = [
    ...new Set(
      selected
        .filter(
          (item) =>
            item.kind === 'create' ||
            (selection[item.model_name] ?? []).includes('vendor')
        )
        .map((item) => item.vendor_to_create)
        .filter((vendor): vendor is string => Boolean(vendor))
    ),
  ]
  const busy = load.isPending || apply.isPending

  const chooseModels = (items: MetadataSyncCandidate[], checked: boolean) =>
    setSelection((previous) => {
      const eligible = items.filter(isMetadataSyncable)
      if (checked) {
        return {
          ...previous,
          ...Object.fromEntries(
            eligible.map((item) => [
              item.model_name,
              Object.hasOwn(previous, item.model_name)
                ? previous[item.model_name]
                : [],
            ])
          ),
        }
      }
      const next = { ...previous }
      for (const item of eligible) {
        delete next[item.model_name]
      }
      return next
    })

  const chooseField = (
    name: string,
    field: MetadataSyncField,
    checked: boolean
  ) =>
    setSelection((previous) => {
      const current = previous[name] ?? []
      let nextFields: MetadataSyncField[]
      if (!checked) {
        nextFields = current.filter((value) => value !== field)
      } else if (current.includes(field)) {
        nextFields = current
      } else {
        nextFields = [...current, field]
      }
      return {
        ...previous,
        [name]: nextFields,
      }
    })

  const chooseAllFields = (checked: boolean) =>
    setSelection((previous) => {
      const next = { ...previous }
      for (const item of selectedExistingModels) {
        next[item.model_name] = checked
          ? item.fields.map((field) => field.field)
          : []
      }
      return next
    })

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => !busy && props.onOpenChange(open)}
      title={t('Sync model metadata')}
      description={t(
        'Review every addition and overwrite before applying. Pricing, channels, and group access are not changed.'
      )}
      contentClassName='sm:max-w-5xl'
      contentHeight='min(68vh, 720px)'
      showCloseButton={!busy}
      footer={
        <>
          <div className='text-muted-foreground mr-auto min-w-0 text-sm'>
            <p>{t('{{count}} selected models', { count: selected.length })}</p>
            {step === 0 && hiddenSelectedCount > 0 && (
              <p className='text-xs'>
                {t('{{count}} selected outside the current filters', {
                  count: hiddenSelectedCount,
                })}
              </p>
            )}
          </div>
          <Button
            variant='outline'
            disabled={busy}
            onClick={() => props.onOpenChange(false)}
          >
            {t('Close')}
          </Button>
          {step > 0 && step < 3 && (
            <Button
              variant='outline'
              disabled={busy}
              onClick={() => setStep(step - 1)}
            >
              {t('Back')}
            </Button>
          )}
          {step < 2 && (
            <Button
              disabled={
                busy ||
                !preview ||
                (step === 0 ? selected.length === 0 : updates.length === 0)
              }
              onClick={() => setStep(step + 1)}
            >
              {step === 0
                ? t('Preview selected changes')
                : t('Review confirmation')}
            </Button>
          )}
          {step === 2 && (
            <Button
              variant='brand'
              disabled={
                busy ||
                updates.length === 0 ||
                !metadataSyncPermissions(
                  updates,
                  preview?.candidates ?? []
                ).every((permission) => canAdmin(currentUser, permission))
              }
              onClick={() => apply.mutate(updates)}
            >
              {busy
                ? t('Applying...')
                : t('Apply {{count}} model changes', { count: updates.length })}
            </Button>
          )}
        </>
      }
    >
      <ol
        className='mb-5 grid grid-cols-2 gap-2 sm:grid-cols-4'
        aria-label={t('Sync steps')}
      >
        {SYNC_WIZARD_STEPS.map((label, index) => (
          <li
            key={label}
            aria-current={step === index ? 'step' : undefined}
            className={
              step === index
                ? 'border-primary bg-primary/5 rounded-lg border p-2 text-sm font-medium'
                : 'text-muted-foreground rounded-lg border p-2 text-sm'
            }
          >
            {index + 1}. {t(label)}
          </li>
        ))}
      </ol>
      {step === 0 && (
        <SyncSelectModelsStep
          locale={locale}
          busy={busy}
          isLoading={load.isPending}
          isError={load.isError}
          error={load.error}
          preview={preview}
          scope={scope}
          search={search}
          onlySyncable={onlySyncable}
          filteredCandidates={filteredCandidates}
          syncableCandidates={syncableCandidates}
          candidates={candidates}
          pageCandidates={pageCandidates}
          pageSyncable={pageSyncable}
          pageSelectedCount={pageSelectedCount}
          selectedCount={selected.length}
          currentPage={currentPage}
          pageCount={pageCount}
          selection={selection}
          onLocaleChange={(nextLocale) => {
            setLocale(nextLocale)
            setPreview(null)
            setSelection({})
            setPage(0)
            load.reset()
          }}
          onLoadPreview={() => load.mutate()}
          onScopeChange={(nextScope) => {
            setScope(nextScope)
            setPage(0)
          }}
          onSearchChange={(nextSearch) => {
            setSearch(nextSearch)
            setPage(0)
          }}
          onOnlySyncableChange={(checked) => {
            setOnlySyncable(checked)
            setPage(0)
          }}
          onChooseModels={chooseModels}
          onClearSelection={() => setSelection({})}
          onPageChange={setPage}
        />
      )}
      {step === 1 && (
        <SyncPreviewFieldsStep
          busy={busy}
          selected={selected}
          changedFieldCount={changedFieldCount}
          selectedFieldCount={selectedFieldCount}
          selection={selection}
          onChooseField={chooseField}
          onChooseAllFields={chooseAllFields}
        />
      )}
      {step === 2 && (
        <SyncConfirmChangesStep
          updates={updates}
          vendors={vendors}
          isError={apply.isError}
          error={apply.error}
          onPreviewAgain={() => {
            setStep(0)
            setPreview(null)
            setSelection({})
            apply.reset()
          }}
        />
      )}
      {step === 3 && apply.data && <SyncResultsStep result={apply.data} />}
    </Dialog>
  )
}
