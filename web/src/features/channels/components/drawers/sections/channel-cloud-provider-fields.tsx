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
import { useEffect } from 'react'
import type { Control, UseFormSetValue } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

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
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useHiddenClickUnlock } from '@/hooks/use-hidden-click-unlock'

import type { ChannelFormValues } from '../../../lib'

type ChannelCloudProviderFieldsProps = {
  control: Control<ChannelFormValues>
  setValue: UseFormSetValue<ChannelFormValues>
  open: boolean
  currentType: number
  sensitiveLocked: boolean
  vertexKeyType: string | undefined
  isBatchMode: boolean
  baseUrlPlaceholder: string
}

export function ChannelCloudProviderFields(
  props: ChannelCloudProviderFieldsProps
) {
  const { t } = useTranslation()

  const {
    unlocked: doubaoApiEditUnlocked,
    handleClick: handleApiConfigSecretClick,
    reset: resetDoubaoApiUnlock,
  } = useHiddenClickUnlock({
    requiredClicks: 10,
    disabled: props.currentType !== 45 || props.sensitiveLocked,
    onUnlock: () => {
      toast.info(t('Doubao custom API address editing unlocked'))
    },
  })

  useEffect(() => {
    if (!props.open) {
      resetDoubaoApiUnlock()
    }
  }, [props.open, resetDoubaoApiUnlock])

  return (
    <>
      {/* Azure (type 3) */}
      {props.currentType === 3 && (
        <>
          <FormField
            control={props.control}
            name='base_url'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('AZURE_OPENAI_ENDPOINT')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t(
                      'e.g., https://docs-test-001.openai.azure.com'
                    )}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t('Your Azure OpenAI endpoint URL')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={props.control}
            name='other'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('Default API Version')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t('e.g., 2025-04-01-preview')}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t('Default API version for this channel')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={props.control}
            name='azure_responses_version'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Responses API Version')}</FormLabel>
                <FormControl>
                  <Input placeholder={t('e.g., preview')} {...field} />
                </FormControl>
                <FormDescription>
                  {t(
                    'Default Responses API version, if empty, will use the API version above'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </>
      )}

      {/* AWS (type 33) */}
      {props.currentType === 33 && (
        <>
          <FormField
            control={props.control}
            name='aws_api_type'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('AWS API')}</FormLabel>
                <Select
                  disabled={props.sensitiveLocked}
                  items={[
                    {
                      value: 'invoke_model',
                      label: t('InvokeModel (legacy)'),
                    },
                    {
                      value: 'mantle',
                      label: t('Mantle (Messages API)'),
                    },
                  ]}
                  onValueChange={field.onChange}
                  value={field.value ?? 'invoke_model'}
                >
                  <FormControl>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value='invoke_model'>
                        {t('InvokeModel (legacy)')}
                      </SelectItem>
                      <SelectItem value='mantle'>
                        {t('Mantle (Messages API)')}
                      </SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormDescription>
                  {t(
                    'Use Mantle for supported Claude models and automatic prompt caching. Keep InvokeModel for older models and Amazon Nova.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={props.control}
            name='aws_key_type'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('AWS Key Format')}</FormLabel>
                <Select
                  disabled={props.sensitiveLocked}
                  items={[
                    {
                      value: 'ak_sk',
                      label: t('AccessKey / SecretAccessKey'),
                    },
                    {
                      value: 'api_key',
                      label: t('API Key'),
                    },
                  ]}
                  onValueChange={field.onChange}
                  value={field.value}
                >
                  <FormControl>
                    <SelectTrigger>
                      <SelectValue placeholder={t('Select key format')} />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value='ak_sk'>
                        {t('AccessKey / SecretAccessKey')}
                      </SelectItem>
                      <SelectItem value='api_key'>{t('API Key')}</SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormDescription>
                  {field.value === 'api_key'
                    ? t('API Key mode: use APIKey|Region')
                    : t('AK/SK mode: use AccessKey|SecretAccessKey|Region')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </>
      )}

      {/* Vertex AI (type 41) */}
      {props.currentType === 41 && (
        <>
          <FormField
            control={props.control}
            name='vertex_key_type'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Vertex AI Key Format')}</FormLabel>
                <Select
                  disabled={props.sensitiveLocked}
                  items={[
                    { value: 'json', label: t('JSON') },
                    {
                      value: 'api_key',
                      label: t('API Key'),
                    },
                  ]}
                  onValueChange={field.onChange}
                  value={field.value}
                >
                  <FormControl>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value='json'>{t('JSON')}</SelectItem>
                      <SelectItem value='api_key'>{t('API Key')}</SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormDescription>
                  {field.value === 'json'
                    ? t('JSON format supports service account JSON files')
                    : t('API Key mode (does not support batch creation)')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={props.control}
            name='vertex_api_version'
            render={({ field }) => (
              <FormItem className='flex items-center justify-between'>
                <div className='space-y-0.5'>
                  <FormLabel>{t('Use Vertex AI v1beta1 endpoint')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Switches Gemini and Imagen requests on this Vertex channel from v1 to v1beta1. Some features require v1beta1; check the Vertex AI documentation.'
                    )}
                  </FormDescription>
                </div>
                <FormControl>
                  <Switch
                    disabled={props.sensitiveLocked}
                    checked={field.value === 'v1beta1'}
                    onCheckedChange={(checked) =>
                      field.onChange(checked ? 'v1beta1' : 'v1')
                    }
                  />
                </FormControl>
              </FormItem>
            )}
          />
          {props.vertexKeyType === 'api_key' && (
            <FormField
              control={props.control}
              name='vertex_project_id'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Vertex AI Project ID')}</FormLabel>
                  <FormControl>
                    <Input placeholder={t('e.g., my-project-123')} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Optional. Without it, Google picks the region; with it, requests go to the deployment region below.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          )}
          {props.vertexKeyType === 'json' && (
            <FormItem>
              <FormLabel>{t('Service account JSON file(s)')}</FormLabel>
              <FormControl>
                <Input
                  type='file'
                  accept='.json,application/json'
                  multiple={props.isBatchMode}
                  onChange={async (e) => {
                    const fileList = e.target.files
                    const files = fileList ? [...fileList] : []
                    // allow re-selecting the same file
                    e.target.value = ''

                    if (files.length === 0) {
                      toast.info(t('Please upload key file(s)'))
                      return
                    }

                    const keys: unknown[] = []
                    for (const file of files) {
                      try {
                        const txt = await file.text()
                        keys.push(JSON.parse(txt))
                      } catch {
                        toast.error(
                          t('Failed to parse JSON file: {{name}}', {
                            name: file.name,
                          })
                        )
                        return
                      }
                    }

                    if (keys.length === 0) {
                      toast.info(t('Please upload key file(s)'))
                      return
                    }

                    const keyValue = props.isBatchMode
                      ? JSON.stringify(keys)
                      : JSON.stringify(keys[0])

                    props.setValue('key', keyValue, {
                      shouldDirty: true,
                      shouldValidate: true,
                    })

                    toast.success(
                      t('Parsed {{count}} service account file(s)', {
                        count: keys.length,
                      })
                    )
                  }}
                />
              </FormControl>
              <FormDescription>
                {props.isBatchMode
                  ? t('Upload multiple JSON files in batch modes')
                  : t('Upload a single service account JSON file')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
          <FormField
            control={props.control}
            name='other'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('Deployment Region')}</FormLabel>
                <FormControl>
                  <Textarea
                    placeholder={t(
                      'e.g., us-central1 or JSON format for model-specific regions'
                    )}
                    rows={3}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t('Enter deployment region or JSON mapping:')} {'{'}
                  {t(
                    '"default": "us-central1", "claude-3-5-sonnet-20240620": "europe-west1"'
                  )}
                  {'}'}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </>
      )}

      {/* VolcEngine (type 45) */}
      {props.currentType === 45 && !doubaoApiEditUnlocked && (
        <FormField
          control={props.control}
          name='base_url'
          render={({ field }) => (
            <FormItem>
              <FormLabel
                required
                className='cursor-pointer select-none'
                onClick={handleApiConfigSecretClick}
              >
                {t('API Base URL')}
              </FormLabel>
              <Select
                disabled={props.sensitiveLocked}
                items={[
                  {
                    value: 'https://ark.cn-beijing.volces.com',
                    label: t('https://ark.cn-beijing.volces.com'),
                  },
                  {
                    value: 'https://ark.ap-southeast.bytepluses.com',
                    label: t('https://ark.ap-southeast.bytepluses.com'),
                  },
                  {
                    value: 'doubao-coding-plan',
                    label: 'doubao-coding-plan',
                  },
                ]}
                onValueChange={field.onChange}
                value={field.value || 'https://ark.cn-beijing.volces.com'}
              >
                <FormControl>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    <SelectItem value='https://ark.cn-beijing.volces.com'>
                      {t('https://ark.cn-beijing.volces.com')}
                    </SelectItem>
                    <SelectItem value='https://ark.ap-southeast.bytepluses.com'>
                      {t('https://ark.ap-southeast.bytepluses.com')}
                    </SelectItem>
                    <SelectItem value='doubao-coding-plan'>
                      doubao-coding-plan
                    </SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FormDescription>
                {t('Select the API endpoint region')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}

      {/* VolcEngine (type 45) - Custom API URL (unlocked) */}
      {props.currentType === 45 && doubaoApiEditUnlocked && (
        <FormField
          control={props.control}
          name='base_url'
          render={({ field }) => (
            <FormItem>
              <FormLabel required>{t('API Base URL')}</FormLabel>
              <FormControl>
                <Input placeholder={props.baseUrlPlaceholder} {...field} />
              </FormControl>
              <FormDescription>
                {t('Enter custom API endpoint URL')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </>
  )
}
