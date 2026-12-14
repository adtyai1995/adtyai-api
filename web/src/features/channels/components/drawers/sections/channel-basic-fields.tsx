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
import type { Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { sideDrawerSwitchItemClassName } from '@/components/drawer-layout'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'

import {
  CHANNEL_SOURCE_OPTIONS,
  FIELD_DESCRIPTIONS,
  FIELD_PLACEHOLDERS,
} from '../../../constants'
import type { ChannelFormValues } from '../../../lib'
import { ChannelBasicSection } from './channel-basic-section'

type ChannelBasicFieldsProps = {
  control: Control<ChannelFormValues>
  isEditing: boolean
  currentType: number
  sensitiveLocked: boolean
}

export function ChannelBasicFields(props: ChannelBasicFieldsProps) {
  const { t } = useTranslation()

  return (
    <div className='scroll-mt-4'>
      <ChannelBasicSection>
        <div className='grid gap-4'>
          <FormField
            control={props.control}
            name='channel_source'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('Channel source')}</FormLabel>
                <Select
                  items={CHANNEL_SOURCE_OPTIONS.map((option) => ({
                    value: option.value,
                    label: t(option.label),
                  }))}
                  value={field.value ?? null}
                  onValueChange={field.onChange}
                >
                  <FormControl>
                    <SelectTrigger>
                      <SelectValue placeholder={t('Select channel source')} />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent alignItemWithTrigger={false}>
                    {CHANNEL_SOURCE_OPTIONS.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {t(option.label)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <FormDescription>
                  {t(
                    'Official and self-managed channels are routed before upstream relays. Within each source, lower multipliers are tried first.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={props.control}
            name='supply_cost_multiplier'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('Supply cost multiplier')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    inputMode='decimal'
                    min={0}
                    step={0.001}
                    value={field.value ?? ''}
                    onChange={(event) => {
                      const value = event.target.value
                      field.onChange(value === '' ? undefined : Number(value))
                    }}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Enter the manually verified supply cost multiplier. This value is required for every channel and has no automatic default.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={props.control}
            name='name'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('Name')}</FormLabel>
                <FormControl>
                  <Input placeholder={t(FIELD_PLACEHOLDERS.NAME)} {...field} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </div>

        {!props.isEditing && (
          <FormField
            control={props.control}
            name='status'
            render={({ field }) => (
              <FormItem className={sideDrawerSwitchItemClassName()}>
                <div className='flex flex-col gap-0.5'>
                  <FormLabel>{t('Enabled')}</FormLabel>
                  <FormDescription className='text-xs'>
                    {t('Enable or disable this channel')}
                  </FormDescription>
                </div>
                <FormControl>
                  <Switch
                    checked={field.value === 1}
                    onCheckedChange={(checked) =>
                      field.onChange(checked ? 1 : 2)
                    }
                  />
                </FormControl>
              </FormItem>
            )}
          />
        )}

        {props.currentType === 1 && (
          <fieldset
            disabled={props.sensitiveLocked}
            className='disabled:opacity-60'
          >
            <FormField
              control={props.control}
              name='openai_organization'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('OpenAI Organization')}</FormLabel>
                  <FormControl>
                    <Input placeholder={t('org-...')} {...field} />
                  </FormControl>
                  <FormDescription>
                    {props.sensitiveLocked
                      ? t('No permission to perform this action')
                      : t(FIELD_DESCRIPTIONS.OPENAI_ORG)}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </fieldset>
        )}
      </ChannelBasicSection>
    </div>
  )
}
