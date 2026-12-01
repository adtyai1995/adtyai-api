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
import { toast } from 'sonner'
import * as z from 'zod'

import {
  SettingsForm,
  SettingsControlGroup,
  SettingsControlChildren,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { Alert, AlertDescription } from '@/components/ui/alert'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { useResetForm } from '../hooks/use-reset-form'
import { useSavePolicy } from './use-save-policy'

const sensitiveSchema = z.object({
  CheckSensitiveEnabled: z.boolean(),
  CheckSensitiveOnPromptEnabled: z.boolean(),
  SensitiveWords: z.string().optional(),
})

type SensitiveFormValues = z.infer<typeof sensitiveSchema>

type RequestChecksSectionProps = {
  defaultValues: SensitiveFormValues
}

export function RequestChecksSection({
  defaultValues,
}: RequestChecksSectionProps) {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const updateOption = useSavePolicy()
  const baselineRef = useRef<SensitiveFormValues>(defaultValues)
  const baselineSerializedRef = useRef<string>(JSON.stringify(defaultValues))
  const form = useForm<SensitiveFormValues>({
    resolver: zodResolver(sensitiveSchema),
    defaultValues,
  })

  useResetForm(form, defaultValues)
  useEffect(() => {
    const serialized = JSON.stringify(defaultValues)
    if (serialized === baselineSerializedRef.current) return
    baselineRef.current = defaultValues
    baselineSerializedRef.current = serialized
  }, [defaultValues])

  const onSubmit = async (values: SensitiveFormValues) => {
    const updates = Object.entries(values).filter(
      ([key, value]) =>
        value !== baselineRef.current[key as keyof SensitiveFormValues]
    )

    if (updates.length === 0) {
      toast.info(t('No changes to save'))
      return
    }

    const proof = await verification.requestVerification({
      scope: 'adty.admin.pricing_policy',
      context: { action: 'request_policy' },
      title: t('Confirm it is you'),
      description: t(
        'Updating request policies requires a fresh verification.'
      ),
    })
    if (!proof?.proof_token) return

    try {
      await updateOption.mutateAsync({
        options: Object.fromEntries(
          updates.map(([key, value]) => [key, String(value ?? '')])
        ),
        proofToken: proof.proof_token,
      })
      baselineRef.current = values
      baselineSerializedRef.current = JSON.stringify(values)
      form.reset(values)
    } catch {
      // Error toast is already surfaced by useSavePolicy's onError handler.
    }
  }

  return (
    <>
      <SettingsSection title={t('Request checks')} bodyClassName='space-y-5'>
        <div className='space-y-1.5'>
          <h4 className='text-[15px] leading-snug font-semibold tracking-tight'>
            {t('Request text filtering')}
          </h4>
          <p className='text-dim max-w-[80ch] text-[13px] leading-relaxed'>
            {t('Source: global settings. Changes take effect after saving.')}{' '}
            {t(
              'Checks text extracted from supported requests against keywords, ignoring case. A match rejects the request before upstream processing and does not affect channel health. Images, audio and generated responses are not checked.'
            )}
          </p>
        </div>
        <Form {...form}>
          <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
            <SettingsPageFormActions
              onSave={form.handleSubmit(onSubmit)}
              isSaving={form.formState.isSubmitting}
              saveLabel='Save sensitive words'
            />
            <Alert>
              <AlertDescription>
                {form.watch('CheckSensitiveEnabled') &&
                form.watch('CheckSensitiveOnPromptEnabled') &&
                form.watch('SensitiveWords')?.trim()
                  ? t(
                      'Prompt text filtering is active with the current form values.'
                    )
                  : t(
                      'Prompt text filtering needs both switches enabled and a non-empty keyword list.'
                    )}
              </AlertDescription>
            </Alert>
            <SettingsControlGroup>
              <FormField
                control={form.control}
                name='CheckSensitiveEnabled'
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{t('Enable filtering')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Blocks messages when sensitive keywords are detected.'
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

              <SettingsControlChildren>
                <FormField
                  control={form.control}
                  name='CheckSensitiveOnPromptEnabled'
                  render={({ field }) => (
                    <SettingsSwitchItem>
                      <SettingsSwitchContent>
                        <FormLabel>{t('Inspect user prompts')}</FormLabel>
                        <FormDescription>
                          {t(
                            'When enabled, prompts are scanned before reaching upstream models.'
                          )}
                        </FormDescription>
                      </SettingsSwitchContent>
                      <FormControl>
                        <Switch
                          disabled={!form.watch('CheckSensitiveEnabled')}
                          checked={field.value}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                    </SettingsSwitchItem>
                  )}
                />
              </SettingsControlChildren>
            </SettingsControlGroup>

            <FormField
              control={form.control}
              name='SensitiveWords'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Blocked keywords')}</FormLabel>
                  <FormControl>
                    <Textarea
                      rows={12}
                      placeholder={t('Enter one keyword per line')}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Each line represents one keyword. Leave blank to disable the list but keep the switch states.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </SettingsForm>
        </Form>
      </SettingsSection>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
