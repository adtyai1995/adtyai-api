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
import { KeyRound } from 'lucide-react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import type { ApiKeyFormValues } from '../../lib'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from '../api-key-group-combobox'

interface ApiKeyBasicSectionProps {
  form: UseFormReturn<ApiKeyFormValues>
  groups: ApiKeyGroupOption[]
  isUpdate: boolean
  onSetExpiry: (months: number, days: number, hours: number) => void
}

export function ApiKeyBasicSection({
  form,
  groups,
  isUpdate,
  onSetExpiry,
}: ApiKeyBasicSectionProps) {
  const { t } = useTranslation()

  return (
    <SideDrawerSection>
      <SideDrawerSectionHeader
        title={t('Basic Information')}
        description={t('Set API key basic information')}
        icon={<KeyRound className='size-4' />}
        iconTone='info'
      />
      <FormField
        control={form.control}
        name='name'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Name')}</FormLabel>
            <FormControl>
              <Input {...field} placeholder={t('Enter a name')} />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='group'
        render={({ field }) => (
          <FormItem>
            <FormLabel required>{t('Group')}</FormLabel>
            <FormControl>
              <ApiKeyGroupCombobox
                options={groups}
                value={field.value}
                onValueChange={field.onChange}
                placeholder={t('Select a group')}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='expired_time'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Expiration Time')}</FormLabel>
            <div className='grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center'>
              <FormControl>
                <DateTimePicker
                  value={field.value ?? undefined}
                  onChange={(date) => field.onChange(date ?? null)}
                  placeholder={t('Never expires')}
                  className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                />
              </FormControl>
              <div className='grid grid-cols-4 gap-2 sm:flex'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => onSetExpiry(0, 0, 0)}
                >
                  {t('Never')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => onSetExpiry(1, 0, 0)}
                >
                  {t('1 Month')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => onSetExpiry(0, 1, 0)}
                >
                  {t('1 Day')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => onSetExpiry(0, 0, 1)}
                >
                  {t('1 Hour')}
                </Button>
              </div>
            </div>
            <FormMessage />
          </FormItem>
        )}
      />

      {!isUpdate && (
        <FormField
          control={form.control}
          name='tokenCount'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Quantity')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  min={1}
                  max={20}
                  step={1}
                  placeholder={t('Number of keys to create')}
                  onChange={(e) =>
                    field.onChange(Number.parseInt(e.target.value, 10) || 1)
                  }
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Create multiple API keys at once (random suffix will be added to names)'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </SideDrawerSection>
  )
}
