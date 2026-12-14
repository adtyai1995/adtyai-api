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
import { useEffect, useRef } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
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

const botProtectionSchema = z.object({
  TurnstileCheckEnabled: z.boolean(),
  TurnstileSiteKey: z.string().optional(),
  TurnstileSecretKey: z.string().optional(),
})

type BotProtectionFormValues = z.infer<typeof botProtectionSchema>

type BotProtectionSectionProps = {
  defaultValues: BotProtectionFormValues
  secretConfigured?: boolean
}

function normalizeValues(
  values: BotProtectionFormValues
): BotProtectionFormValues {
  return {
    ...values,
    TurnstileSiteKey: values.TurnstileSiteKey?.trim() ?? '',
  }
}

export function BotProtectionSection({
  defaultValues,
  secretConfigured = false,
}: BotProtectionSectionProps) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const normalizedDefaults = normalizeValues(defaultValues)

  const form = useForm<BotProtectionFormValues>({
    resolver: zodResolver(botProtectionSchema),
    defaultValues: normalizedDefaults,
  })

  const baselineRef = useRef<BotProtectionFormValues>(defaultValues)
  const baselineSerializedRef = useRef<string>(JSON.stringify(defaultValues))

  useEffect(() => {
    const nextDefaults = normalizeValues(defaultValues)
    const serialized = JSON.stringify(defaultValues)
    if (serialized === baselineSerializedRef.current) return
    baselineRef.current = defaultValues
    baselineSerializedRef.current = serialized
    form.reset(nextDefaults, { keepDirtyValues: true })
  }, [defaultValues, form])

  const onSubmit = async (data: BotProtectionFormValues) => {
    const normalized = normalizeValues(data)
    const updates = Object.entries(normalized)
      .filter(([key, value]) => {
        if (key === 'TurnstileSecretKey') {
          return typeof value === 'string' && value.trim() !== ''
        }
        return (
          value !== baselineRef.current[key as keyof BotProtectionFormValues]
        )
      })
      .map(([key, value]) => ({
        key,
        value:
          key === 'TurnstileSecretKey'
            ? String(value ?? '').trim()
            : (value ?? ''),
      }))
    updates.sort((a, b) => {
      const order = (key: string) => {
        if (key !== 'TurnstileCheckEnabled') return 1
        return data.TurnstileCheckEnabled ? 2 : 0
      }
      return order(a.key) - order(b.key)
    })

    const { succeeded } = await updateBatch(updates, {
      notifyNoChanges: true,
      onItemSaved: (entry) => {
        if (entry.key === 'TurnstileSecretKey') {
          form.setValue('TurnstileSecretKey', '')
        }
        baselineRef.current = {
          ...baselineRef.current,
          [entry.key]: entry.key === 'TurnstileSecretKey' ? '' : entry.value,
        }
        baselineSerializedRef.current = JSON.stringify(baselineRef.current)
      },
    })
    if (succeeded) {
      form.reset({ ...normalized, TurnstileSecretKey: '' })
    }
  }

  return (
    <SettingsSection title={t('Bot Protection')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={isPending}
          />
          <FormField
            control={form.control}
            name='TurnstileCheckEnabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable Turnstile')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Protect login and registration with Cloudflare Turnstile'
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

          <FormField
            control={form.control}
            name='TurnstileSiteKey'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Site Key')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t('Your Turnstile site key')}
                    autoComplete='off'
                    {...field}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='TurnstileSecretKey'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Secret Key')}</FormLabel>
                <FormControl>
                  <Input
                    type='password'
                    placeholder={
                      secretConfigured
                        ? t('Configured (leave blank to keep unchanged)')
                        : t('Your Turnstile secret key')
                    }
                    autoComplete='new-password'
                    {...field}
                  />
                </FormControl>
                {secretConfigured && (
                  <FormDescription>
                    {t(
                      'A secret key is already configured. Leave blank to keep it unchanged.'
                    )}
                  </FormDescription>
                )}
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
