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
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { getSyncLocaleOptions } from '../../constants'
import type {
  MetadataSyncCandidate,
  MetadataSyncField,
  MetadataSyncPreview,
  MetadataSyncResult,
  MetadataSyncSelection,
  SyncLocale,
} from '../../types'
import {
  SYNC_FIELD_LABELS,
  SYNC_REASON_LABELS,
  formatSyncFieldValue,
  getSyncFieldImpact,
  isMetadataSyncable,
} from './sync-wizard-helpers'

type SyncSelectModelsStepProps = {
  locale: SyncLocale
  busy: boolean
  isLoading: boolean
  isError: boolean
  error: unknown
  preview: MetadataSyncPreview | null
  scope: string
  search: string
  onlySyncable: boolean
  filteredCandidates: MetadataSyncCandidate[]
  syncableCandidates: MetadataSyncCandidate[]
  candidates: MetadataSyncCandidate[]
  pageCandidates: MetadataSyncCandidate[]
  pageSyncable: MetadataSyncCandidate[]
  pageSelectedCount: number
  selectedCount: number
  currentPage: number
  pageCount: number
  selection: Record<string, MetadataSyncField[]>
  onLocaleChange: (locale: SyncLocale) => void
  onLoadPreview: () => void
  onScopeChange: (scope: string) => void
  onSearchChange: (search: string) => void
  onOnlySyncableChange: (checked: boolean) => void
  onChooseModels: (items: MetadataSyncCandidate[], checked: boolean) => void
  onClearSelection: () => void
  onPageChange: (page: number) => void
}

export function SyncSelectModelsStep({
  locale,
  busy,
  isLoading,
  isError,
  error,
  preview,
  scope,
  search,
  onlySyncable,
  filteredCandidates,
  syncableCandidates,
  candidates,
  pageCandidates,
  pageSyncable,
  pageSelectedCount,
  selectedCount,
  currentPage,
  pageCount,
  selection,
  onLocaleChange,
  onLoadPreview,
  onScopeChange,
  onSearchChange,
  onOnlySyncableChange,
  onChooseModels,
  onClearSelection,
  onPageChange,
}: SyncSelectModelsStepProps) {
  const { t } = useTranslation()

  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-end gap-3'>
        <div className='space-y-1'>
          <Label>{t('Metadata language')}</Label>
          <Select
            value={locale}
            disabled={busy}
            items={getSyncLocaleOptions(t)}
            onValueChange={(value) => {
              if (value) onLocaleChange(value as SyncLocale)
            }}
          >
            <SelectTrigger className='w-44' aria-label={t('Metadata language')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {getSyncLocaleOptions(t).map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {option.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <Button variant='outline' disabled={busy} onClick={onLoadPreview}>
          {t('Load metadata preview')}
        </Button>
      </div>
      {isLoading && <LoadingState />}
      {isError && (
        <ErrorState
          description={
            error instanceof Error
              ? error.message
              : t('Failed to preview metadata')
          }
          onRetry={onLoadPreview}
        />
      )}
      {preview && (
        <>
          <div className='text-muted-foreground space-y-1 text-xs break-all'>
            <p>
              {t('Models source')}: {preview.source.models_url}
            </p>
            <p>
              {t('Vendors source')}: {preview.source.vendors_url}
            </p>
            <p>
              {t('Metadata language')}: {preview.source.locale}
            </p>
          </div>
          <div className='flex flex-wrap gap-3'>
            <Select
              value={scope}
              onValueChange={(value) => onScopeChange(value ?? 'site')}
              items={[
                { value: 'site', label: t('Models used on this site') },
                { value: 'catalog', label: t('Upstream model list') },
              ]}
            >
              <SelectTrigger
                aria-label={t('Sync scope')}
                className='w-full sm:w-64'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value='site'>
                    {t('Models used on this site')}
                  </SelectItem>
                  <SelectItem value='catalog'>
                    {t('Upstream model list')}
                  </SelectItem>
                </SelectGroup>
              </SelectContent>
            </Select>
            <Input
              className='w-full sm:w-64'
              placeholder={t('Search models...')}
              aria-label={t('Search models')}
              value={search}
              onChange={(event) => onSearchChange(event.target.value)}
            />
          </div>
          <div className='space-y-3'>
            <div className='flex flex-wrap items-center gap-3'>
              <label className='flex cursor-pointer items-center gap-2 text-sm'>
                <Checkbox
                  checked={onlySyncable}
                  onCheckedChange={(checked) =>
                    onOnlySyncableChange(Boolean(checked))
                  }
                />
                {t('Only show syncable models')}
              </label>
              <p className='text-dim text-[12.5px]' role='status'>
                {t(
                  '{{total}} models · {{syncable}} syncable · {{skipped}} skipped this time',
                  {
                    total: filteredCandidates.length,
                    syncable: syncableCandidates.length,
                    skipped:
                      filteredCandidates.length - syncableCandidates.length,
                  }
                )}
              </p>
            </div>
            <div className='flex flex-wrap gap-2'>
              <Button
                variant='outline'
                size='sm'
                className='h-auto min-h-7 max-w-full py-1.5 whitespace-normal'
                disabled={busy || syncableCandidates.length === 0}
                onClick={() => onChooseModels(syncableCandidates, true)}
              >
                {t('Select all syncable models (all pages, {{count}})', {
                  count: syncableCandidates.length,
                })}
              </Button>
              <Button
                variant='ghost'
                size='sm'
                disabled={busy || selectedCount === 0}
                onClick={onClearSelection}
              >
                {t('Clear selection')}
              </Button>
            </div>
            {syncableCandidates.length === 0 && candidates.length > 0 && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'No models can be synced with the current filters. Adjust the search or sync scope.'
                )}
              </p>
            )}
          </div>
          <StaticDataTable
            data={pageCandidates}
            getRowKey={(item) => item.model_name}
            emptyContent={
              <EmptyState
                className='min-h-36 p-4'
                title={
                  onlySyncable
                    ? t('No syncable models')
                    : t('No models match these filters')
                }
                description={t(
                  'No models can be synced with the current filters. Adjust the search or sync scope.'
                )}
              />
            }
            columns={[
              {
                id: 'select',
                header: (
                  <Checkbox
                    checked={
                      pageSyncable.length > 0 &&
                      pageSelectedCount === pageSyncable.length
                    }
                    indeterminate={
                      pageSelectedCount > 0 &&
                      pageSelectedCount < pageSyncable.length
                    }
                    disabled={busy || pageSyncable.length === 0}
                    aria-label={t('Select syncable models on this page')}
                    onCheckedChange={(checked) =>
                      onChooseModels(pageSyncable, Boolean(checked))
                    }
                  />
                ),
                cell: (item) =>
                  isMetadataSyncable(item) ? (
                    <Checkbox
                      checked={Object.hasOwn(selection, item.model_name)}
                      disabled={busy}
                      aria-label={t('Select {{name}}', {
                        name: item.model_name,
                      })}
                      onCheckedChange={(checked) =>
                        onChooseModels([item], Boolean(checked))
                      }
                    />
                  ) : (
                    <span className='text-muted-foreground'>—</span>
                  ),
              },
              {
                id: 'name',
                header: t('Model'),
                cell: (item) => (
                  <span className='block max-w-64 font-mono text-sm break-all whitespace-normal'>
                    {item.model_name}
                  </span>
                ),
              },
              {
                id: 'kind',
                header: t('Planned action'),
                cell: (item) => t(SYNC_REASON_LABELS[item.kind]),
              },
              {
                id: 'vendor',
                header: t('Vendor'),
                cell: (item) => item.upstream?.vendor || '—',
              },
            ]}
          />
          <div className='flex items-center justify-end gap-3 text-sm'>
            <span>{t('{{count}} models', { count: candidates.length })}</span>
            <Button
              variant='outline'
              size='sm'
              disabled={currentPage === 0}
              onClick={() => onPageChange(currentPage - 1)}
            >
              {t('Previous')}
            </Button>
            <span>
              {currentPage + 1} / {pageCount}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={currentPage + 1 >= pageCount}
              onClick={() => onPageChange(currentPage + 1)}
            >
              {t('Next')}
            </Button>
          </div>
        </>
      )}
    </div>
  )
}

export function SyncPreviewFieldsStep({
  busy,
  selected,
  changedFieldCount,
  selectedFieldCount,
  selection,
  onChooseField,
  onChooseAllFields,
}: {
  busy: boolean
  selected: MetadataSyncCandidate[]
  changedFieldCount: number
  selectedFieldCount: number
  selection: Record<string, MetadataSyncField[]>
  onChooseField: (
    name: string,
    field: MetadataSyncField,
    checked: boolean
  ) => void
  onChooseAllFields: (checked: boolean) => void
}) {
  const { t } = useTranslation()

  return (
    <div className='space-y-5'>
      <div className='space-y-3'>
        {selected.some((item) => item.kind === 'create') && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'New models: all metadata shown below will be imported automatically. No selection is needed.'
            )}
          </p>
        )}
        {changedFieldCount > 0 && (
          <>
            <p className='text-muted-foreground text-sm'>
              {t(
                'Existing models: select fields to replace their current values with the values on the right. Unselected fields stay unchanged.'
              )}
            </p>
            <div className='flex flex-wrap items-center gap-2'>
              <Button
                variant='outline'
                size='sm'
                className='h-auto min-h-7 max-w-full py-1.5 whitespace-normal'
                disabled={busy || selectedFieldCount === changedFieldCount}
                onClick={() => onChooseAllFields(true)}
              >
                {t('Select all changed fields')}
              </Button>
              <Button
                variant='ghost'
                size='sm'
                className='h-auto min-h-7 max-w-full py-1.5 whitespace-normal'
                disabled={busy || selectedFieldCount === 0}
                onClick={() => onChooseAllFields(false)}
              >
                {t('Clear field selection')}
              </Button>
              <p className='text-dim text-[12.5px]' role='status'>
                {t('{{selected}} of {{total}} changed fields selected', {
                  selected: selectedFieldCount,
                  total: changedFieldCount,
                })}
              </p>
            </div>
          </>
        )}
      </div>
      {selected.map((item) => (
        <section key={item.model_name} className='space-y-2'>
          <h3 className='font-mono text-sm font-semibold break-all'>
            {item.model_name} · {t(SYNC_REASON_LABELS[item.kind])}
          </h3>
          <StaticDataTable
            data={item.fields}
            columns={[
              {
                id: 'select',
                header: t('Apply'),
                cell: (field) => (
                  <Checkbox
                    aria-label={t('Apply {{field}} for {{name}}', {
                      field: t(SYNC_FIELD_LABELS[field.field]),
                      name: item.model_name,
                    })}
                    checked={
                      item.kind === 'create' ||
                      (selection[item.model_name] ?? []).includes(field.field)
                    }
                    disabled={item.kind === 'create'}
                    onCheckedChange={(checked) =>
                      onChooseField(
                        item.model_name,
                        field.field,
                        Boolean(checked)
                      )
                    }
                  />
                ),
              },
              {
                id: 'field',
                header: t('Field'),
                cell: (field) => {
                  const impactText = getSyncFieldImpact(field.field, t)
                  return (
                    <div className='w-44 max-w-60 space-y-1 whitespace-normal'>
                      <span>{t(SYNC_FIELD_LABELS[field.field])}</span>
                      {impactText && (
                        <p className='text-warning text-xs'>{impactText}</p>
                      )}
                    </div>
                  )
                },
              },
              {
                id: 'local',
                header: t('Current value'),
                cell: (field) => (
                  <pre className='max-h-32 max-w-64 overflow-auto text-xs break-words whitespace-pre-wrap'>
                    {item.kind === 'create'
                      ? '—'
                      : formatSyncFieldValue(field.field, field.local, t)}
                  </pre>
                ),
              },
              {
                id: 'upstream',
                header: t('Change To'),
                cell: (field) => (
                  <pre className='max-h-32 max-w-64 overflow-auto text-xs break-words whitespace-pre-wrap'>
                    {formatSyncFieldValue(field.field, field.upstream, t)}
                  </pre>
                ),
              },
            ]}
          />
        </section>
      ))}
    </div>
  )
}

export function SyncConfirmChangesStep({
  updates,
  vendors,
  isError,
  error,
  onPreviewAgain,
}: {
  updates: MetadataSyncSelection[]
  vendors: string[]
  isError: boolean
  error: unknown
  onPreviewAgain: () => void
}) {
  const { t } = useTranslation()

  return (
    <div className='space-y-4'>
      <p className='text-sm'>
        {t(
          'Only the changes listed here will be committed. If any write fails, none of these changes are applied.'
        )}
      </p>
      <StaticDataTable
        data={updates}
        columns={[
          {
            id: 'model',
            header: t('Model'),
            cell: (item) => (
              <span className='font-mono text-sm'>{item.model_name}</span>
            ),
          },
          {
            id: 'action',
            header: t('Planned action'),
            cell: (item) =>
              item.create ? t('Create metadata') : t('Update selected fields'),
          },
          {
            id: 'fields',
            header: t('Fields'),
            cell: (item) =>
              item.fields
                .map((field) => t(SYNC_FIELD_LABELS[field]))
                .join(', '),
          },
        ]}
      />
      <p className='text-sm'>
        {t('New vendors')}: {vendors.join(', ') || t('None')}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Importing metadata does not add channels, enable model access, or configure prices.'
        )}
      </p>
      {isError && (
        <ErrorState
          description={
            error instanceof Error ? error.message : t('Metadata sync failed')
          }
          action={
            <Button variant='outline' onClick={onPreviewAgain}>
              {t('Preview again')}
            </Button>
          }
        />
      )}
    </div>
  )
}

export function SyncResultsStep({ result }: { result: MetadataSyncResult }) {
  const { t } = useTranslation()

  return (
    <div className='space-y-4' role='status'>
      <h3 className='font-semibold'>{t('Metadata sync completed')}</h3>
      <p>
        {t(
          '{{created}} models created, {{updated}} models updated, {{vendors}} vendors created.',
          {
            created: result.created_models.length,
            updated: result.updated_models.length,
            vendors: result.created_vendors.length,
          }
        )}
      </p>
      <StaticDataTable
        data={[
          ...result.created_models.map((name) => ({
            name,
            result: t('Create metadata'),
          })),
          ...result.updated_models.map((item) => ({
            name: item.model_name,
            result: item.fields
              .map((field) => t(SYNC_FIELD_LABELS[field]))
              .join(', '),
          })),
        ]}
        columns={[
          { id: 'model', header: t('Model'), cell: (item) => item.name },
          {
            id: 'result',
            header: t('Applied changes'),
            cell: (item) => item.result,
          },
        ]}
      />
      <p className='text-sm'>
        {t('New vendors')}: {result.created_vendors.join(', ') || t('None')}
      </p>
    </div>
  )
}
