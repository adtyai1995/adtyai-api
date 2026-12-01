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
import { Code2, Palette } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { ContentSection } from '@/components/layout'
import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { useBatchUpdateOptions } from '../hooks/use-update-option'
import { RateLimitVisualEditor } from './rate-limit-visual-editor'

const isValidJSON = (value: string | undefined) => {
  if (!value || value.trim() === '') return true
  try {
    const parsed = JSON.parse(value)
    if (typeof parsed !== 'object' || Array.isArray(parsed)) {
      return false
    }
    for (const [, val] of Object.entries(parsed)) {
      if (!Array.isArray(val) || val.length !== 2) return false
      if (typeof val[0] !== 'number' || typeof val[1] !== 'number') return false
      if (val[0] < 0 || val[1] < 1) return false
      if (val[0] > 2147483647 || val[1] > 2147483647) return false
    }
    return true
  } catch {
    return false
  }
}

const createRateLimitSchema = (t: (key: string) => string) =>
  z.object({
    ModelRequestRateLimitEnabled: z.boolean(),
    ModelRequestRateLimitDurationMinutes: z
      .number({ error: t('Please enter a valid number') })
      .int(t('Enter a positive integer'))
      .min(1, t('Interval must be at least 1 minute'))
      .max(1440, t('Interval must be at most 1440 minutes')),
    ModelRequestRateLimitCount: z
      .number({ error: t('Please enter a valid number') })
      .int(t('Value must be a non-negative integer'))
      .min(0, t('Value must be at least 0'))
      .max(100000000, t('Value must be at most 100,000,000')),
    ModelRequestRateLimitSuccessCount: z
      .number({ error: t('Please enter a valid number') })
      .int(t('Enter a positive integer'))
      .min(1, t('Must be ≥ 1'))
      .max(100000000, t('Value must be at most 100,000,000')),
    ModelRequestRateLimitGroup: z
      .string()
      .optional()
      .refine(isValidJSON, {
        message: t('Invalid JSON format or values out of allowed range'),
      }),
  })

type RateLimitFormValues = z.infer<ReturnType<typeof createRateLimitSchema>>

type RateLimitSectionProps = {
  defaultValues: RateLimitFormValues
}

export function RateLimitSection({ defaultValues }: RateLimitSectionProps) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const [useVisualEditor, setUseVisualEditor] = useState(true)

  const rateLimitSchema = createRateLimitSchema(t)

  const form = useForm<RateLimitFormValues>({
    resolver: zodResolver(rateLimitSchema),
    mode: 'onChange', // Enable real-time validation
    defaultValues,
  })

  const baselineRef = useRef<RateLimitFormValues>(defaultValues)
  const baselineSerializedRef = useRef<string>(JSON.stringify(defaultValues))

  useEffect(() => {
    const serialized = JSON.stringify(defaultValues)
    if (serialized === baselineSerializedRef.current) return
    baselineRef.current = defaultValues
    baselineSerializedRef.current = serialized
    form.reset(defaultValues, { keepDirtyValues: true })
  }, [defaultValues, form])

  const onSubmit = async (values: RateLimitFormValues) => {
    const entries = Object.entries(values)
      .filter(
        ([key, value]) =>
          value !== baselineRef.current[key as keyof RateLimitFormValues]
      )
      .map(([key, value]) => ({ key, value: value ?? '' }))

    const { succeeded } = await updateBatch(entries, {
      notifyNoChanges: true,
      onItemSaved: (entry) => {
        baselineRef.current = {
          ...baselineRef.current,
          [entry.key]: entry.value,
        }
        baselineSerializedRef.current = JSON.stringify(baselineRef.current)
      },
    })
    if (succeeded) {
      form.reset(values)
    }
  }

  return (
    <Form {...form}>
      <div className='flex min-w-0 flex-col gap-8'>
        <SettingsSection title={t('Rate Limiting')}>
          <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
            <SettingsPageFormActions
              onSave={form.handleSubmit(onSubmit)}
              isSaving={isPending}
              saveLabel='Save rate limits'
            />
            <FormField
              control={form.control}
              name='ModelRequestRateLimitEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Enable rate limiting')}</FormLabel>
                    <FormDescription>
                      {t(
                        'This controls model request rate limiting. Web/API route throttling is configured by environment variables and may still return 429.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />

            <div className='grid max-w-3xl gap-5 md:grid-cols-3'>
              <FormField
                control={form.control}
                name='ModelRequestRateLimitDurationMinutes'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Limit period')}</FormLabel>
                    <FormControl>
                      <div className='flex items-center gap-2'>
                        <Input
                          type='number'
                          min={1}
                          max={1440}
                          step={1}
                          className='w-32'
                          {...field}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseInt(e.target.value, 10) || 1
                            )
                          }
                        />
                        <span className='text-muted-foreground shrink-0 text-sm whitespace-nowrap'>
                          {t('minutes')}
                        </span>
                      </div>
                    </FormControl>
                    <FormDescription>
                      {t('Time window for rate limiting')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='ModelRequestRateLimitCount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Max requests per period')}</FormLabel>
                    <FormControl>
                      <div className='flex items-center gap-2'>
                        <Input
                          type='number'
                          min={0}
                          max={100000000}
                          step={1}
                          className='w-32'
                          {...field}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseInt(e.target.value, 10) || 0
                            )
                          }
                        />
                        <span className='text-muted-foreground shrink-0 text-sm whitespace-nowrap'>
                          {t('times')}
                        </span>
                      </div>
                    </FormControl>
                    <FormDescription>
                      {t('Including failed requests, 0 = unlimited')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='ModelRequestRateLimitSuccessCount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Max successful requests')}</FormLabel>
                    <FormControl>
                      <div className='flex items-center gap-2'>
                        <Input
                          type='number'
                          min={1}
                          max={100000000}
                          step={1}
                          className='w-32'
                          {...field}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseInt(e.target.value, 10) || 1
                            )
                          }
                        />
                        <span className='text-muted-foreground shrink-0 text-sm whitespace-nowrap'>
                          {t('times')}
                        </span>
                      </div>
                    </FormControl>
                    <FormDescription>
                      {t('Only successful requests')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>
          </SettingsForm>
        </SettingsSection>

        <ContentSection
          title={t('Group-based rate limits')}
          actions={
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => setUseVisualEditor(!useVisualEditor)}
            >
              {useVisualEditor ? (
                <>
                  <Code2 className='mr-2 h-4 w-4' />
                  {t('JSON Mode')}
                </>
              ) : (
                <>
                  <Palette className='mr-2 h-4 w-4' />
                  {t('Visual Mode')}
                </>
              )}
            </Button>
          }
        >
          <FormField
            control={form.control}
            name='ModelRequestRateLimitGroup'
            render={({ field }) => (
              <FormItem>
                <FormLabel className='sr-only'>
                  {t('Group-based rate limits')}
                </FormLabel>
                <FormControl>
                  {useVisualEditor ? (
                    <RateLimitVisualEditor
                      value={field.value || ''}
                      onChange={field.onChange}
                    />
                  ) : (
                    <JsonCodeEditor
                      value={field.value || ''}
                      onChange={field.onChange}
                      name={field.name}
                      onBlur={field.onBlur}
                      textareaRef={field.ref}
                      placeholder={`{\n  "default": [200, 100],\n  "vip": [0, 1000]\n}`}
                      aria-invalid={Boolean(
                        form.formState.errors.ModelRequestRateLimitGroup
                      )}
                    />
                  )}
                </FormControl>
                {!useVisualEditor && (
                  <FormDescription>
                    <div className='space-y-1 text-xs'>
                      <p className='font-semibold'>{t('Format:')}</p>
                      <ul className='list-inside list-disc space-y-0.5 pl-2'>
                        <li>
                          {t('JSON object:')}{' '}
                          {`{"groupName": [maxRequests, maxSuccess]}`}
                        </li>
                        <li>
                          {t('Example:')}{' '}
                          {`{"default": [200, 100], "vip": [0, 1000]}`}
                        </li>
                        <li>
                          {t(
                            'maxRequests ≥ 0, maxSuccess ≥ 1, both ≤ 2,147,483,647'
                          )}
                        </li>
                        <li>
                          {t(
                            'Group config overrides global limits, shares the same period'
                          )}
                        </li>
                      </ul>
                    </div>
                  </FormDescription>
                )}
                <FormMessage />
              </FormItem>
            )}
          />
        </ContentSection>
      </div>
    </Form>
  )
}
