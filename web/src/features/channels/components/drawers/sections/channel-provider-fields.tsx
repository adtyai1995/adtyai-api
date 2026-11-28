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
import { AlertCircle, Route } from 'lucide-react'
import { type ReactNode, useMemo } from 'react'
import type { Control, UseFormSetValue } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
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
import { Switch } from '@/components/ui/switch'

import type { TaskPluginOption } from '../../../api'
import {
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_TASK_PLUGIN,
  CHANNEL_TYPE_VLLM,
  CHANNEL_TYPE_WARNINGS,
} from '../../../constants'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  getAdvancedCustomStats,
  type ChannelFormValues,
} from '../../../lib'
import { assessBaseUrlTrust } from '../../../lib/task-plugin-base-url'
import { ADVANCED_CUSTOM_ROUTE_TYPE_PREVIEW_LIMIT } from '../channel-mutate-helpers'
import { ChannelApiAccessSection } from './channel-api-access-section'
import { ChannelCloudProviderFields } from './channel-cloud-provider-fields'

type ChannelProviderFieldsProps = {
  control: Control<ChannelFormValues>
  setValue: UseFormSetValue<ChannelFormValues>
  open: boolean
  currentType: number
  currentBaseUrl: string | undefined
  currentAdvancedCustom: string | undefined
  vertexKeyType: string | undefined
  isBatchMode: boolean
  sensitiveLocked: boolean
  baseUrlPlaceholder: string
  boundTaskPlugin: TaskPluginOption | undefined
  onOpenAdvancedCustomEditor: () => void
  children: ReactNode
}

export function ChannelProviderFields(props: ChannelProviderFieldsProps) {
  const { t } = useTranslation()

  const advancedCustomStats = useMemo(
    () => getAdvancedCustomStats(props.currentAdvancedCustom),
    [props.currentAdvancedCustom]
  )
  const advancedCustomRouteTypeLabels =
    advancedCustomStats.routeTypeLabels.slice(
      0,
      ADVANCED_CUSTOM_ROUTE_TYPE_PREVIEW_LIMIT
    )
  const hiddenAdvancedCustomRouteTypeCount =
    advancedCustomStats.routeTypeLabels.length -
    advancedCustomRouteTypeLabels.length
  const advancedCustomRouteTypeTitle =
    hiddenAdvancedCustomRouteTypeCount > 0
      ? advancedCustomStats.routeTypeLabels.join(', ')
      : undefined

  // The plugin author proposes the destination host once a default is
  // prefilled, so the admin is told when the key would travel over plain HTTP
  // or to a private network before the channel is saved.
  const taskPluginBaseUrlTrust =
    props.currentType === CHANNEL_TYPE_TASK_PLUGIN
      ? assessBaseUrlTrust(props.currentBaseUrl)
      : null

  return (
    <div className='scroll-mt-4'>
      <ChannelApiAccessSection>
        {CHANNEL_TYPE_WARNINGS[props.currentType] && (
          <Alert>
            <AlertDescription>
              {t(CHANNEL_TYPE_WARNINGS[props.currentType])}
            </AlertDescription>
          </Alert>
        )}

        {props.sensitiveLocked && (
          <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
            <AlertDescription>
              {t('No permission to perform this action')}
            </AlertDescription>
          </Alert>
        )}

        <div className='border-border/60 bg-muted/10 rounded-lg border p-4'>
          <fieldset
            disabled={props.sensitiveLocked}
            className='space-y-4 disabled:opacity-60'
          >
            <ChannelCloudProviderFields
              control={props.control}
              setValue={props.setValue}
              open={props.open}
              currentType={props.currentType}
              sensitiveLocked={props.sensitiveLocked}
              vertexKeyType={props.vertexKeyType}
              isBatchMode={props.isBatchMode}
              baseUrlPlaceholder={props.baseUrlPlaceholder}
            />

            {/* Custom (type 8) */}
            {props.currentType === 8 && (
              <FormField
                control={props.control}
                name='base_url'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>
                      {t('Full Base URL (supports')} {'{'}
                      {t('model')}
                      {'}'} {t('variable)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t(
                          'e.g., https://api.openai.com/v1/chat/completions'
                        )}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t('Enter the complete URL, supports')} {'{'}
                      {t('model')}
                      {'}'} {t('variable')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* Xunfei/Spark (type 18) */}
            {props.currentType === 18 && (
              <FormField
                control={props.control}
                name='other'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Model Version')}</FormLabel>
                    <FormControl>
                      <Input placeholder={t('e.g., v2.1')} {...field} />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Spark model version, e.g., v2.1 (version number in API URL)'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* OpenRouter (type 20) */}
            {props.currentType === 20 && (
              <FormField
                control={props.control}
                name='is_enterprise_account'
                render={({ field }) => (
                  <FormItem className='flex items-center justify-between'>
                    <div className='space-y-0.5'>
                      <FormLabel>{t('Enterprise Account')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Enable if this is an OpenRouter enterprise account with special response format'
                        )}
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        disabled={props.sensitiveLocked}
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
            )}

            {/* AI Proxy Library (type 21) */}
            {props.currentType === 21 && (
              <FormField
                control={props.control}
                name='other'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Knowledge Base ID')}</FormLabel>
                    <FormControl>
                      <Input placeholder={t('e.g., 123456')} {...field} />
                    </FormControl>
                    <FormDescription>
                      {t('Enter the knowledge base ID')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* FastGPT (type 22) */}
            {props.currentType === 22 && (
              <FormField
                control={props.control}
                name='base_url'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Private Deployment URL')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={props.baseUrlPlaceholder}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'For private deployments, format: https://fastgpt.run/api/openapi'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* SunoAPI (type 36) */}
            {props.currentType === 36 && (
              <FormField
                control={props.control}
                name='base_url'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>
                      {t('API Base URL (Important: Not Chat API)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t(
                          'e.g., https://api.example.com (path before /suno)'
                        )}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Enter the path before /suno, usually just the domain'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* Cloudflare Workers AI (type 39) */}
            {props.currentType === 39 && (
              <FormField
                control={props.control}
                name='other'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Account ID')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t('e.g., d6b5da8hk1awo8nap34ube6gh')}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t('Your Cloudflare Account ID')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* SiliconFlow (type 40) */}
            {props.currentType === 40 && (
              <Alert>
                <AlertDescription>
                  {t('Referral link:')}{' '}
                  <a
                    href='https://cloud.siliconflow.cn/i/hij0YNTZ'
                    target='_blank'
                    rel='noopener noreferrer'
                    className='text-primary underline'
                  >
                    {t('https://cloud.siliconflow.cn/i/hij0YNTZ')}
                  </a>
                </AlertDescription>
              </Alert>
            )}

            {/* Coze (type 49) */}
            {props.currentType === 49 && (
              <FormField
                control={props.control}
                name='other'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel required>{t('Agent ID')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t('e.g., 7342866812345')}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t('Enter the Coze agent ID')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {/* General base_url for other types */}
            {![3, 8, 22, 36, 45].includes(props.currentType) && (
              <FormField
                control={props.control}
                name='base_url'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel
                      required={
                        props.currentType === CHANNEL_TYPE_TASK_PLUGIN ||
                        props.currentType === CHANNEL_TYPE_VLLM ||
                        props.currentType === CHANNEL_TYPE_SGLANG
                      }
                    >
                      {t('Base URL')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        placeholder={props.baseUrlPlaceholder}
                        {...field}
                      />
                    </FormControl>
                    {props.currentType !== CHANNEL_TYPE_TASK_PLUGIN && (
                      <FormDescription>
                        {t(
                          'Custom API base URL. For official channels, the system has built-in addresses. Only fill this for third-party proxy sites or special endpoints. Do not add /v1 or trailing slash.'
                        )}
                      </FormDescription>
                    )}
                    {props.currentType === CHANNEL_TYPE_TASK_PLUGIN &&
                      !props.boundTaskPlugin?.baseUrl && (
                        <FormDescription>
                          {t(
                            'The upstream address this plugin sends requests to. The plugin declares no default, so it must be filled in.'
                          )}
                        </FormDescription>
                      )}
                    {props.currentType === CHANNEL_TYPE_TASK_PLUGIN &&
                      props.boundTaskPlugin?.baseUrl && (
                        <FormDescription className='flex flex-wrap items-center gap-x-1'>
                          <span>{t('Plugin default')}:</span>
                          <span className='font-mono break-all'>
                            {props.boundTaskPlugin.baseUrl}
                          </span>
                          {(field.value ?? '').trim().replace(/\/+$/, '') !==
                            props.boundTaskPlugin.baseUrl && (
                            <Button
                              type='button'
                              variant='link'
                              size='xs'
                              className='h-auto p-0'
                              onClick={() =>
                                props.setValue(
                                  'base_url',
                                  props.boundTaskPlugin?.baseUrl ?? '',
                                  {
                                    shouldDirty: true,
                                    shouldValidate: true,
                                  }
                                )
                              }
                            >
                              {t('Use default')}
                            </Button>
                          )}
                        </FormDescription>
                      )}
                    <FormMessage />
                    {(taskPluginBaseUrlTrust?.plainHttp ||
                      taskPluginBaseUrlTrust?.privateHost) && (
                      <Alert>
                        <AlertCircle />
                        <AlertDescription>
                          {taskPluginBaseUrlTrust?.plainHttp &&
                            t(
                              'This base URL uses plain HTTP, so the channel key is sent unencrypted.'
                            )}
                          {taskPluginBaseUrlTrust?.plainHttp &&
                            taskPluginBaseUrlTrust?.privateHost &&
                            ' '}
                          {taskPluginBaseUrlTrust?.privateHost &&
                            t(
                              'This base URL points at a private or local network host. Make sure it is an upstream you control.'
                            )}
                        </AlertDescription>
                      </Alert>
                    )}
                  </FormItem>
                )}
              />
            )}

            {props.currentType === CHANNEL_TYPE_ADVANCED_CUSTOM && (
              <FormField
                control={props.control}
                name='advanced_custom'
                render={({ field }) => (
                  <FormItem className='space-y-3 border-y py-4'>
                    <div className='flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between'>
                      <div className='space-y-2'>
                        <FormLabel>{t('Advanced Custom Routes')}</FormLabel>
                        <div className='flex flex-wrap gap-2'>
                          <Badge variant='secondary'>
                            {t('Routes')}: {advancedCustomStats.routeCount}
                          </Badge>
                          {advancedCustomRouteTypeLabels.map((label) => (
                            <Badge
                              key={label}
                              variant='outline'
                              className='max-w-[12rem]'
                              title={label}
                            >
                              <span className='truncate'>{label}</span>
                            </Badge>
                          ))}
                          {hiddenAdvancedCustomRouteTypeCount > 0 && (
                            <Badge
                              variant='outline'
                              title={advancedCustomRouteTypeTitle}
                            >
                              +{hiddenAdvancedCustomRouteTypeCount}
                            </Badge>
                          )}
                          {!advancedCustomStats.valid && (
                            <Badge variant='destructive'>
                              {t('Incomplete')}
                            </Badge>
                          )}
                        </div>
                      </div>
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={props.onOpenAdvancedCustomEditor}
                      >
                        <Route className='mr-2 h-4 w-4' />
                        {t('Configure routes')}
                      </Button>
                    </div>
                    <FormControl>
                      <input type='hidden' {...field} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            {props.children}
          </fieldset>
        </div>
      </ChannelApiAccessSection>
    </div>
  )
}
