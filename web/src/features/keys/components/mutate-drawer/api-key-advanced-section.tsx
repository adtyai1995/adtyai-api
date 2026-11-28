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
import { ChevronDown, Settings2 } from 'lucide-react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'

import type { ApiKeyFormValues } from '../../lib'

interface ApiKeyAdvancedSectionProps {
  form: UseFormReturn<ApiKeyFormValues>
  models: string[]
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function ApiKeyAdvancedSection({
  form,
  models,
  open,
  onOpenChange,
}: ApiKeyAdvancedSectionProps) {
  const { t } = useTranslation()

  return (
    <Collapsible open={open} onOpenChange={onOpenChange}>
      <SideDrawerSection>
        <CollapsibleTrigger
          render={
            <button
              type='button'
              className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
            />
          }
        >
          <SideDrawerSectionHeader
            className='flex-1'
            title={t('Advanced Settings')}
            description={t('Set API key access restrictions')}
            icon={<Settings2 className='size-4' />}
          />
          <ChevronDown
            className={cn(
              'text-muted-foreground size-4 shrink-0 transition-transform',
              open && 'rotate-180'
            )}
          />
        </CollapsibleTrigger>
        <CollapsibleContent>
          <div className='flex flex-col gap-4 pt-2'>
            <FormField
              control={form.control}
              name='model_limits'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Model Limits')}</FormLabel>
                  <FormControl>
                    <MultiSelect
                      options={models.map((m) => ({
                        label: m,
                        value: m,
                      }))}
                      selected={field.value}
                      onChange={field.onChange}
                      placeholder={t('Select models (empty for allow all)')}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Limit which models can be used with this key')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='rate_limit_per_minute'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Requests per minute')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      value={field.value ?? 0}
                      onChange={(event) =>
                        field.onChange(
                          event.target.value === ''
                            ? 0
                            : Number(event.target.value)
                        )
                      }
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Empty or zero means no extra limit on this key')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='rate_limit_tpm'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Tokens per minute (TPM)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      step={1}
                      value={field.value ?? 0}
                      onChange={(event) =>
                        field.onChange(
                          event.target.value === ''
                            ? 0
                            : Number(event.target.value)
                        )
                      }
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Empty or zero means no extra limit on this key')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='rate_limit_concurrency'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Max concurrent requests')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      step={1}
                      value={field.value ?? 0}
                      onChange={(event) =>
                        field.onChange(
                          event.target.value === ''
                            ? 0
                            : Number(event.target.value)
                        )
                      }
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Empty or zero means no extra limit on this key')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='allow_ips'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('IP Whitelist (supports CIDR)')}</FormLabel>
                  <FormControl>
                    <Textarea
                      {...field}
                      className='min-h-20 resize-none'
                      placeholder={t(
                        'One IP per line (empty for no restriction)'
                      )}
                      rows={3}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='allow_user_quota_query'
              render={({ field }) => (
                <FormItem className={sideDrawerSwitchItemClassName()}>
                  <div className='flex flex-col gap-0.5'>
                    <FormLabel className='text-sm'>
                      {t('Allow querying user quota')}
                    </FormLabel>
                    <FormDescription className='text-xs'>
                      {t(
                        "When enabled, this API key can be used to check your account's remaining and used quota."
                      )}
                    </FormDescription>
                  </div>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </FormItem>
              )}
            />
          </div>
        </CollapsibleContent>
      </SideDrawerSection>
    </Collapsible>
  )
}
