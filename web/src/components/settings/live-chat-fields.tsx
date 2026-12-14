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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { FieldLabel, FieldLegend, FieldSet } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { useAdtySite } from '@/lib/adty-site'
import { isChatOrigin } from '@/lib/chat/config'
import type { ChatSettings } from '@/lib/site-types'

import type { validateChat } from './live-chat'

function ChatDeploymentHint() {
  const { t } = useTranslation()
  const { data } = useAdtySite()
  if (!data || isChatOrigin(data.chat_origin ?? '')) return null
  return (
    <p role='status' className='text-destructive text-sm'>
      {t('Configure a separate HTTPS chat origin before enabling SaleSmartly.')}{' '}
      {t(
        'To save the project ID for later, select Off or Tawk.to before saving.'
      )}
    </p>
  )
}

export function LiveChatFields(props: {
  value: ChatSettings
  onChange: (patch: Partial<ChatSettings>) => void
  disabled: boolean
  validation: ReturnType<typeof validateChat>
}) {
  const { t } = useTranslation()
  const id = useId()
  const provider = props.value.chat_provider
  const { invalidProject, invalidProperty, invalidWidget } = props.validation
  const providers = [
    { value: 'off', label: t('Off') },
    { value: 'tawk', label: t('Tawk.to') },
    { value: 'salesmartly', label: t('SaleSmartly') },
  ]
  const tawkFields = [
    {
      key: 'tawk_property_id',
      label: t('Tawk.to property ID'),
      invalid: invalidProperty,
    },
    {
      key: 'tawk_widget_id',
      label: t('Tawk.to widget ID'),
      invalid: invalidWidget,
    },
  ] as const
  return (
    <FieldSet className='max-w-3xl min-w-0'>
      <FieldLegend variant='label' id={`${id}-provider`}>
        {t('Live chat provider')}
      </FieldLegend>
      <RadioGroup
        aria-labelledby={`${id}-provider`}
        value={provider}
        onValueChange={(value: string) =>
          props.onChange({ chat_provider: value })
        }
        disabled={props.disabled}
        className='grid-cols-1 sm:grid-cols-3'
      >
        {providers.map((option) => (
          <FieldLabel
            key={option.value}
            htmlFor={`${id}-${option.value}`}
            className='w-full cursor-pointer gap-2.5 rounded-lg border px-3 py-2.5 font-medium transition-colors has-data-disabled:cursor-not-allowed has-data-disabled:opacity-50'
          >
            <RadioGroupItem id={`${id}-${option.value}`} value={option.value} />
            {option.label}
          </FieldLabel>
        ))}
      </RadioGroup>
      {provider === 'tawk' && (
        <div className='grid gap-4 sm:grid-cols-2'>
          {tawkFields.map(({ key, label, invalid }) => (
            <div key={key} className='min-w-0 space-y-2'>
              <Label htmlFor={`${id}-${key}`}>{label}</Label>
              <Input
                id={`${id}-${key}`}
                autoComplete='off'
                spellCheck={false}
                disabled={props.disabled}
                value={props.value[key]}
                aria-required='true'
                aria-invalid={invalid}
                aria-describedby={invalid ? `${id}-${key}-error` : undefined}
                onChange={(event) =>
                  props.onChange({ [key]: event.target.value.trim() })
                }
              />
              {invalid && (
                <p
                  id={`${id}-${key}-error`}
                  role='alert'
                  className='text-destructive text-xs'
                >
                  {props.value[key].trim()
                    ? t(
                        'Tawk.to IDs may only contain letters, digits, hyphens and underscores (up to 64 characters).'
                      )
                    : t('Required')}
                </p>
              )}
            </div>
          ))}
        </div>
      )}
      {provider === 'salesmartly' && (
        <div className='min-w-0 space-y-2'>
          <ChatDeploymentHint />
          <Label htmlFor={`${id}-project`}>{t('SaleSmartly project ID')}</Label>
          <Input
            id={`${id}-project`}
            autoComplete='off'
            spellCheck={false}
            disabled={props.disabled}
            value={props.value.salesmartly_project}
            aria-required='true'
            aria-invalid={invalidProject}
            aria-describedby={`${id}-format`}
            onChange={(event) =>
              props.onChange({ salesmartly_project: event.target.value })
            }
          />
          <p
            id={`${id}-format`}
            role={invalidProject ? 'alert' : undefined}
            className={
              invalidProject
                ? 'text-destructive text-xs'
                : 'text-muted-foreground text-xs'
            }
          >
            {t(
              'Use the format project_123_456_789 without .js (up to 96 characters).'
            )}
          </p>
        </div>
      )}
      {provider !== 'salesmartly' && invalidProject && (
        <p role='alert' className='text-destructive text-xs'>
          {t('Select SaleSmartly to correct or clear the project ID.')}
        </p>
      )}
      {provider !== 'tawk' && (invalidProperty || invalidWidget) && (
        <p role='alert' className='text-destructive text-xs'>
          {t('Select Tawk.to to correct or clear invalid IDs.')}
        </p>
      )}
    </FieldSet>
  )
}
