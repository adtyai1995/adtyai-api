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
import { useMutation } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { healthLabel } from '@/features/model-status/lib/channel-labels'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { formatShanghaiUnix } from '@/lib/dayjs'

import {
  approvedSourceSchema,
  sourceConfig,
  sourceFormats,
  supportsRegion,
  type sourceFormSchema,
  testSource,
  type OfficialSource,
  type SourceData,
} from './model-probe-sources'

type SourceFields = z.input<typeof sourceFormSchema>

type SourceDialogProps = {
  source?: OfficialSource
  conflict?: ReactNode
  data: SourceData
  onClose: () => void
  onSave: (source: OfficialSource) => Promise<boolean>
  busy: boolean
}

export function SourceDialog(props: SourceDialogProps) {
  const { t } = useTranslation()
  const initial = sourceConfig(props.source)
  const form = useForm<
    SourceFields,
    unknown,
    z.output<typeof sourceFormSchema>
  >({
    defaultValues: {
      ...initial,
      statusMap: JSON.stringify(initial.statusMap, null, 2),
    },
    resolver: zodResolver(approvedSourceSchema(props.data.allowedHosts)),
  })
  const format = form.watch('format')
  useDraftNavigation(form.formState.isDirty)
  const test = useMutation({ mutationFn: testSource })
  const busy = props.busy || test.isPending || form.formState.isSubmitting
  const submit = form.handleSubmit(async (source) => {
    if (
      !props.source &&
      props.data.sources.some((item) => item.id === source.id)
    ) {
      form.setError(
        'id',
        { message: t('Source ID already exists.') },
        { shouldFocus: true }
      )
      return
    }
    if (await props.onSave(source)) props.onClose()
  })
  const field = (
    name: Exclude<keyof SourceFields, 'enabled' | 'format'>,
    label: string,
    hint?: string
  ) => {
    const id = `source-${name}`
    const error = form.formState.errors[name]
    const interval = name === 'intervalMinutes'
    const control = {
      id,
      'aria-invalid': !!error,
      'aria-describedby': `${id}-hint`,
    }
    let message = error?.message ? t(error.message) : hint
    if (error && interval) {
      message = t('Whole number from {{min}} to {{max}}', { min: 0, max: 60 })
    }
    return (
      <div className='min-w-0 space-y-1.5'>
        <Label htmlFor={id}>{label}</Label>
        {name === 'statusMap' ? (
          <Textarea
            {...control}
            className='font-mono'
            {...form.register(name)}
          />
        ) : (
          <Input
            {...control}
            readOnly={name === 'id' && !!props.source}
            type={interval ? 'number' : 'text'}
            min={interval ? 0 : undefined}
            max={interval ? 60 : undefined}
            {...form.register(name, { valueAsNumber: interval })}
          />
        )}
        {message && (
          <p
            id={`${id}-hint`}
            role={error ? 'alert' : undefined}
            className={error ? 'text-destructive text-xs' : 'text-dim text-xs'}
          >
            {message}
          </p>
        )}
      </div>
    )
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && (!busy || props.conflict)) props.onClose()
      }}
      title={
        props.source ? t('Edit official source') : t('Add official source')
      }
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            disabled={busy && !props.conflict}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={form.handleSubmit((source) => test.mutate(source))}
          >
            {test.isPending ? t('Testing...') : t('Test source')}
          </Button>
          <Button
            type='submit'
            form='official-source'
            variant='brand'
            disabled={busy}
          >
            {t('Save source')}
          </Button>
        </>
      }
    >
      {props.conflict}
      <form
        id='official-source'
        onSubmit={submit}
        noValidate
        onChange={() => test.reset()}
      >
        <fieldset disabled={busy} className='grid min-w-0 gap-4 sm:grid-cols-2'>
          {field('id', t('Source ID'))}
          {field('name', t('Source name'))}
          {field('platform', t('Platform'))}
          <div className='space-y-1.5'>
            <Label htmlFor='source-format'>{t('Feed format')}</Label>
            <NativeSelect
              id='source-format'
              className='w-full'
              {...form.register('format', {
                onChange: () => {
                  form.setValue('region', '', { shouldDirty: true })
                  form.setValue('statusMap', '{}', { shouldDirty: true })
                  for (const field of [
                    'statusPath',
                    'uptimePath',
                    'uptimePeriod',
                  ] as const) {
                    form.setValue(field, '', { shouldDirty: true })
                  }
                  form.clearErrors([
                    'region',
                    'component',
                    'statusPath',
                    'uptimePath',
                    'uptimePeriod',
                    'statusMap',
                  ])
                },
              })}
            >
              {sourceFormats.map((format) => (
                <NativeSelectOption value={format} key={format}>
                  {format}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <div className='min-w-0 space-y-1 sm:col-span-2'>
            {field('url', t('Feed URL'))}
            <p className='text-dim text-xs break-words'>
              {t('Allowed hosts: {{hosts}}', {
                hosts: props.data.allowedHosts.join(', ') || '—',
              })}
            </p>
          </div>
          <div className='sm:col-span-2'>
            {field('pageUrl', t('Status page URL (optional)'))}
          </div>
          {field(
            'component',
            format === 'statuspage' || format === 'cloud'
              ? t('Service component')
              : t('Component (optional)')
          )}
          {supportsRegion(format) &&
            field(
              'region',
              t('Region (optional)'),
              t('Regional feeds need a region before groups can use them.')
            )}
          {format === 'json' && (
            <>
              {field('statusPath', t('Status path'))}
              {field('uptimePath', t('Uptime path (optional)'))}
              {field('uptimePeriod', t('Uptime period'))}
            </>
          )}
          {field(
            'intervalMinutes',
            t('Refresh interval (minutes)'),
            t('Use 0 to inherit the official refresh interval.')
          )}
          {format === 'json' && (
            <div className='sm:col-span-2'>
              {field(
                'statusMap',
                t('Status mapping (JSON)'),
                t(
                  'Allowed values: operational, degraded, partial_outage, major_outage, maintenance, unknown.'
                )
              )}
            </div>
          )}
          <Controller
            name='enabled'
            control={form.control}
            render={({ field }) => (
              <SettingsSwitchField
                className='py-0'
                disabled={busy}
                controlId='source-enabled'
                label={t('Enable source')}
                checked={field.value}
                onCheckedChange={(value) => {
                  test.reset()
                  field.onChange(value)
                }}
              />
            )}
          />
          {test.data && (
            <p role='status' className='text-sm'>
              {t('Test result: {{status}} · {{time}}', {
                status: healthLabel(test.data.status, t),
                time: formatShanghaiUnix(test.data.time),
              })}
            </p>
          )}
        </fieldset>
      </form>
    </Dialog>
  )
}
