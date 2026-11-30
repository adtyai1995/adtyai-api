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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Separator } from '@/components/ui/separator'
import { Textarea } from '@/components/ui/textarea'
import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getTranslationFieldErrorKey,
  TRANSLATION_MAX_CHARS_MAX,
  TRANSLATION_MAX_CHARS_MIN,
  TRANSLATION_RETRY_LIMIT_MAX,
  TRANSLATION_TIMEOUT_SEC_MAX,
  type LastTranslationTask,
  type TranslationDraft,
  type TranslationNumberFieldKey,
  type TranslationUsage,
  type TranslationView,
} from './api'

const NUMBER_FIELD_DESCRIPTORS: {
  key: TranslationNumberFieldKey
  labelKey: string
  min: number
  max?: number
}[] = [
  {
    key: 'timeout_sec',
    labelKey: 'Timeout (seconds, 0 = default)',
    min: 0,
    max: TRANSLATION_TIMEOUT_SEC_MAX,
  },
  {
    key: 'concurrency',
    labelKey: 'Concurrent calls',
    min: 1,
  },
  {
    key: 'max_chars',
    labelKey: 'Maximum characters (1–2500)',
    min: TRANSLATION_MAX_CHARS_MIN,
    max: TRANSLATION_MAX_CHARS_MAX,
  },
  {
    key: 'daily_quota',
    labelKey: 'Daily calls',
    min: 1,
  },
  {
    key: 'retry_limit',
    labelKey: 'Retries with the backup model (0–2)',
    min: 0,
    max: TRANSLATION_RETRY_LIMIT_MAX,
  },
]

function ConfigGate(props: {
  isPending: boolean
  isError: boolean
  error: unknown
  onRetry: () => void
  children: ReactNode
}) {
  const { t } = useTranslation()
  if (props.isPending) return <LoadingState />
  if (props.isError) {
    return (
      <ErrorState
        description={getServerErrorMessage(props.error, t('Failed to load'))}
        onRetry={props.onRetry}
      />
    )
  }
  return props.children
}

export function TranslationConfigSection(props: {
  configPending: boolean
  configError: boolean
  configErrorObj: unknown
  configData: TranslationView | undefined
  usageData: TranslationUsage | undefined
  usageIsError: boolean
  draft: TranslationDraft
  ready: boolean
  pending: boolean
  error: string
  objectKey: string
  source: string
  result: string
  lastTask: LastTranslationTask | null
  onRetryLoad: () => void
  onDraftPatch: (patch: Partial<TranslationDraft>) => void
  onSave: () => void
  onTest: () => void
  onObjectKeyChange: (value: string) => void
  onSourceChange: (value: string) => void
  onTranslate: () => void
  onRetryTask: (objectKey: string, version: number) => void
}) {
  const { t } = useTranslation()
  const independent = props.draft.mode === 'independent'
  const budgetErrorKey = getTranslationFieldErrorKey(
    'daily_budget_usd',
    props.draft.daily_budget_usd
  )
  const formatTime = (value?: number) =>
    value ? formatTimestamp(value) : t('Never')

  return (
    <SettingsSection title={t('System translation')} bodyClassName='space-y-6'>
      <p className='text-dim max-w-[80ch] text-[13px] leading-relaxed'>
        {t(
          'Chinese stays available when English is not ready. Customers are not charged.'
        )}
      </p>
      <ConfigGate
        isPending={props.configPending}
        isError={props.configError}
        error={props.configErrorObj}
        onRetry={props.onRetryLoad}
      >
        <div className='flex flex-col gap-6'>
          <div className='bg-muted/40 flex flex-col gap-4 rounded-xl p-4'>
            <dl className='grid gap-x-6 gap-y-2 text-sm sm:grid-cols-3'>
              <div>
                <dt className='text-dim text-[12px]'>{t('Saved')}</dt>
                <dd className='mt-0.5 font-medium tabular-nums'>
                  {formatTime(props.configData?.saved_at)}
                </dd>
              </div>
              <div>
                <dt className='text-dim text-[12px]'>
                  {t('Last test passed')}
                </dt>
                <dd className='mt-0.5 font-medium tabular-nums'>
                  {formatTime(props.configData?.tested_at)}
                </dd>
              </div>
              <div>
                <dt className='text-dim text-[12px]'>
                  {t('Last translation')}
                </dt>
                <dd className='mt-0.5 font-medium tabular-nums'>
                  {formatTime(props.configData?.translated_at)}
                </dd>
              </div>
            </dl>
            <section
              aria-label={t('Today')}
              className='border-border flex flex-col gap-1 border-t pt-3 text-sm'
            >
              <h4 className='text-[13.5px] font-semibold'>
                {t('Today (UTC)')}
              </h4>
              {props.usageIsError && (
                <p className='text-dim text-[13px]'>
                  {t('Failed to load data')}
                </p>
              )}
              {props.usageData && (
                <p className='text-dim text-[13px] tabular-nums'>
                  {t('Calls')} {props.usageData.calls ?? 0} · {t('Failures')}{' '}
                  {props.usageData.failures ?? 0} · {t('Average latency')}{' '}
                  {props.usageData.calls
                    ? Math.round(
                        (props.usageData.latency_ms ?? 0) /
                          props.usageData.calls
                      )
                    : 0}{' '}
                  ms
                  {props.usageData.cost_usd
                    ? ` · ${t('Estimated cost')} $${props.usageData.cost_usd}`
                    : ''}
                  {Number(props.draft.daily_quota) > 0
                    ? ` · ${t('Daily limit')} ${props.draft.daily_quota.trim()}`
                    : ''}
                  {Number(props.draft.daily_budget_usd) > 0
                    ? ` · ${t('Daily budget limit')} $${props.draft.daily_budget_usd.trim()}`
                    : ''}
                </p>
              )}
            </section>
          </div>

          <div className='grid max-w-3xl gap-x-6 gap-y-4 sm:grid-cols-2'>
            <div className='flex flex-col gap-1.5'>
              <Label
                htmlFor='translator-mode'
                className='text-[13.5px] leading-snug font-semibold'
              >
                {t('Translator')}
              </Label>
              <NativeSelect
                id='translator-mode'
                value={props.draft.mode}
                onChange={(event) =>
                  props.onDraftPatch({ mode: event.target.value })
                }
              >
                <NativeSelectOption value='platform'>
                  {t('Platform model')}
                </NativeSelectOption>
                <NativeSelectOption value='independent'>
                  {t('Independent API')}
                </NativeSelectOption>
              </NativeSelect>
            </div>
            {independent && (
              <div className='flex flex-col gap-1.5'>
                <Label
                  htmlFor='translator-protocol'
                  className='text-[13.5px] leading-snug font-semibold'
                >
                  {t('Protocol')}
                </Label>
                <NativeSelect
                  id='translator-protocol'
                  value={props.draft.protocol}
                  onChange={(event) =>
                    props.onDraftPatch({ protocol: event.target.value })
                  }
                >
                  <NativeSelectOption value='openai'>
                    OpenAI Chat Completions
                  </NativeSelectOption>
                  <NativeSelectOption value='anthropic'>
                    Anthropic Messages
                  </NativeSelectOption>
                </NativeSelect>
              </div>
            )}
            {independent && (
              <div className='flex max-w-xl flex-col gap-1.5 sm:col-span-2'>
                <Label
                  htmlFor='translator-base-url'
                  className='text-[13.5px] leading-snug font-semibold'
                >
                  {t('API address (https)')}
                </Label>
                <Input
                  id='translator-base-url'
                  value={props.draft.base_url}
                  onChange={(event) =>
                    props.onDraftPatch({ base_url: event.target.value })
                  }
                />
              </div>
            )}
            {independent && (
              <div className='flex max-w-xl flex-col gap-1.5 sm:col-span-2'>
                <Label
                  htmlFor='translator-token'
                  className='text-[13.5px] leading-snug font-semibold'
                >
                  {t('API key')}
                </Label>
                <Input
                  id='translator-token'
                  type='password'
                  autoComplete='off'
                  placeholder={
                    props.configData?.token_mask
                      ? t('Saved: {{mask}}. Leave empty to keep it.', {
                          mask: props.configData.token_mask,
                        })
                      : t('Not configured')
                  }
                  value={props.draft.token}
                  onChange={(event) =>
                    props.onDraftPatch({ token: event.target.value })
                  }
                />
              </div>
            )}
            <div className='flex flex-col gap-1.5'>
              <Label
                htmlFor='translator-model'
                className='text-[13.5px] leading-snug font-semibold'
              >
                {t('Model')}
              </Label>
              <Input
                id='translator-model'
                value={props.draft.model_name}
                onChange={(event) =>
                  props.onDraftPatch({ model_name: event.target.value })
                }
              />
            </div>
            <div className='flex flex-col gap-1.5'>
              <Label
                htmlFor='translator-backup'
                className='text-[13.5px] leading-snug font-semibold'
              >
                {t('Backup model')}
              </Label>
              <Input
                id='translator-backup'
                value={props.draft.backup_model}
                onChange={(event) =>
                  props.onDraftPatch({ backup_model: event.target.value })
                }
              />
            </div>
          </div>

          <div className='grid max-w-3xl gap-x-6 gap-y-4 sm:grid-cols-2 lg:grid-cols-3'>
            {NUMBER_FIELD_DESCRIPTORS.map((field) => {
              const fieldErrorKey = getTranslationFieldErrorKey(
                field.key,
                props.draft[field.key]
              )
              return (
                <div key={field.key} className='flex flex-col gap-1.5'>
                  <Label
                    htmlFor={`translator-${field.key}`}
                    className='text-[13.5px] leading-snug font-semibold'
                  >
                    {t(field.labelKey)}
                  </Label>
                  <Input
                    id={`translator-${field.key}`}
                    type='number'
                    inputMode='numeric'
                    min={field.min}
                    max={field.max}
                    step={1}
                    aria-invalid={fieldErrorKey !== null}
                    className='tabular-nums sm:max-w-40'
                    value={props.draft[field.key]}
                    onChange={(event) =>
                      props.onDraftPatch({ [field.key]: event.target.value })
                    }
                  />
                  {fieldErrorKey ? (
                    <p className='text-destructive text-xs'>
                      {t(fieldErrorKey)}
                    </p>
                  ) : null}
                </div>
              )
            })}
            <div className='flex flex-col gap-1.5'>
              <Label
                htmlFor='translator-daily_budget_usd'
                className='text-[13.5px] leading-snug font-semibold'
              >
                {t('Daily budget (USD)')}
              </Label>
              <Input
                id='translator-daily_budget_usd'
                type='number'
                inputMode='decimal'
                min={0.01}
                step='any'
                required
                placeholder='5.00'
                aria-invalid={budgetErrorKey !== null}
                className='tabular-nums sm:max-w-40'
                value={props.draft.daily_budget_usd}
                onChange={(event) =>
                  props.onDraftPatch({
                    daily_budget_usd: event.target.value,
                  })
                }
              />
              {budgetErrorKey ? (
                <p className='text-destructive text-xs'>{t(budgetErrorKey)}</p>
              ) : null}
            </div>
          </div>

          <SettingsSwitchField
            controlId='translator-enabled'
            checked={props.draft.enabled}
            onCheckedChange={(value) => props.onDraftPatch({ enabled: value })}
            label={t('Use this translator')}
            className='max-w-3xl py-1'
          />

          <SettingsSwitchField
            controlId='translator-auto-translate-tickets'
            checked={props.draft.auto_translate_tickets}
            onCheckedChange={(value) =>
              props.onDraftPatch({ auto_translate_tickets: value })
            }
            label={t('Auto-translate support tickets')}
            description={t(
              'Disabled by default. Automatically translates customer-facing ticket replies when enabled, which increases translation API usage and cost.'
            )}
            className='max-w-3xl py-1'
          />

          <div className='flex flex-wrap gap-2'>
            <Button
              variant='brand'
              type='button'
              disabled={props.pending || !props.ready}
              onClick={props.onSave}
            >
              {t('Save')}
            </Button>
            <Button
              variant='outline'
              type='button'
              disabled={props.pending || !props.configData?.saved_at}
              onClick={props.onTest}
            >
              {t('Test connection')}
            </Button>
          </div>

          <Separator />

          <div className='flex max-w-3xl flex-col gap-4'>
            <div className='flex max-w-sm flex-col gap-1.5'>
              <Label
                htmlFor='translator-object-key'
                className='text-[13.5px] leading-snug font-semibold'
              >
                {t('Object key')}
              </Label>
              <Input
                id='translator-object-key'
                placeholder='notice:manual'
                value={props.objectKey}
                onChange={(event) =>
                  props.onObjectKeyChange(event.target.value)
                }
              />
            </div>
            <div className='flex flex-col gap-1.5'>
              <Label
                htmlFor='translator-source'
                className='text-[13.5px] leading-snug font-semibold'
              >
                {t('Chinese source')}
              </Label>
              <Textarea
                id='translator-source'
                value={props.source}
                onChange={(event) => props.onSourceChange(event.target.value)}
              />
            </div>
            <div className='flex flex-wrap gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending || props.source.trim() === ''}
                onClick={props.onTranslate}
              >
                {t('Translate')}
              </Button>
              {props.lastTask?.status === 'failed' && (
                <Button
                  type='button'
                  variant='outline'
                  disabled={props.pending}
                  onClick={() => {
                    if (props.lastTask) {
                      props.onRetryTask(
                        props.lastTask.object_key,
                        props.lastTask.version
                      )
                    }
                  }}
                >
                  {t('Retry task')}
                </Button>
              )}
            </div>
            {props.result && (
              <p className='text-sm whitespace-pre-wrap'>{props.result}</p>
            )}
          </div>

          {props.error && (
            <p className='text-destructive text-sm'>{props.error}</p>
          )}
        </div>
      </ConfigGate>
    </SettingsSection>
  )
}
