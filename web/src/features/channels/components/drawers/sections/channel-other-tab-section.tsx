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
import { FileText, RefreshCw, Settings } from 'lucide-react'
import { useMemo } from 'react'
import { type Control, type UseFormSetValue, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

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

import {
  FIELD_DESCRIPTIONS,
  FIELD_PLACEHOLDERS,
  MODEL_FETCHABLE_TYPES,
} from '../../../constants'
import type { ChannelFormValues } from '../../../lib'
import { ChannelConfigurationBlockCard } from '../channel-configuration'
import {
  formatUnixTime,
  parseUpstreamUpdateMeta,
  UPSTREAM_DETECTED_MODEL_PREVIEW_LIMIT,
} from '../channel-mutate-helpers'
import { CardHeading, SubHeading } from './channel-section-headings'

const HTTP2_SHARD_ITEMS = Array.from({ length: 8 }, (_, index) => {
  const value = String(index + 1)
  return { value, label: value }
})

type ChannelOtherTabSectionProps = {
  control: Control<ChannelFormValues>
  setValue: UseFormSetValue<ChannelFormValues>
  currentType: number
  sensitiveLocked: boolean
}

export function ChannelOtherTabSection(props: ChannelOtherTabSectionProps) {
  const { t } = useTranslation()

  const [
    currentHttpProtocol,
    upstreamModelUpdateCheckEnabled,
    currentSettings,
  ] = useWatch({
    control: props.control,
    name: [
      'http_protocol',
      'upstream_model_update_check_enabled',
      'settings',
    ] as const,
  })

  const upstreamUpdateMeta = useMemo(
    () => parseUpstreamUpdateMeta(currentSettings),
    [currentSettings]
  )

  const upstreamDetectedModelsPreview = upstreamUpdateMeta.detectedModels.slice(
    0,
    UPSTREAM_DETECTED_MODEL_PREVIEW_LIMIT
  )
  const upstreamDetectedModelsOmittedCount =
    upstreamUpdateMeta.detectedModels.length -
    upstreamDetectedModelsPreview.length

  return (
    <>
      <ChannelConfigurationBlockCard
        block='extraSettings'
        control={props.control}
        ariaLabel={t('Channel Extra Settings')}
        className='space-y-4'
      >
        {(status) => (
          <>
            <CardHeading
              status={status}
              title={t('Channel Extra Settings')}
              icon={<Settings className='size-4' />}
            />
            <fieldset
              disabled={props.sensitiveLocked}
              className='space-y-4 disabled:opacity-60'
            >
              <FormField
                control={props.control}
                name='disable_task_polling_sleep'
                render={({ field }) => (
                  <FormItem className='flex items-center justify-between px-4 py-3'>
                    <div className='space-y-0.5'>
                      <FormLabel>
                        {t('Skip async task polling delay')}
                      </FormLabel>
                      <FormDescription>
                        {t(
                          'Do not wait one second between polling async tasks for this channel'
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

              <FormField
                control={props.control}
                name='proxy'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Proxy Address')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t('socks5://user:pass@host:port')}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Network proxy for this channel (supports HTTP, HTTPS, SOCKS5, and SOCKS5H)'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={props.control}
                name='http_protocol'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('HTTP Protocol')}</FormLabel>
                    <Select
                      disabled={props.sensitiveLocked}
                      items={[
                        {
                          value: 'auto',
                          label: t('Auto'),
                        },
                        {
                          value: 'http1',
                          label: t('HTTP/1.1'),
                        },
                      ]}
                      value={field.value || 'auto'}
                      onValueChange={(value) => {
                        const nextProtocol =
                          value === 'http1' ? 'http1' : 'auto'
                        field.onChange(nextProtocol)
                        if (nextProtocol === 'http1') {
                          props.setValue('http2_connection_shards', 1, {
                            shouldDirty: true,
                            shouldValidate: true,
                          })
                        }
                      }}
                    >
                      <FormControl>
                        <SelectTrigger>
                          <SelectValue />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent alignItemWithTrigger={false}>
                        <SelectGroup>
                          <SelectItem value='auto'>{t('Auto')}</SelectItem>
                          <SelectItem value='http1'>{t('HTTP/1.1')}</SelectItem>
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormDescription>
                      {t(
                        'Auto negotiates HTTP/2 when available. HTTP/1.1 forces multiple keep-alive connections under concurrency.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={props.control}
                name='http2_connection_shards'
                render={({ field }) => {
                  const http1Selected = currentHttpProtocol === 'http1'
                  return (
                    <FormItem>
                      <FormLabel>{t('HTTP/2 Connection Shards')}</FormLabel>
                      <Select
                        items={HTTP2_SHARD_ITEMS}
                        value={String(field.value || 1)}
                        disabled={props.sensitiveLocked || http1Selected}
                        onValueChange={(value) => {
                          field.onChange(Number(value))
                        }}
                      >
                        <FormControl>
                          <SelectTrigger
                            disabled={props.sensitiveLocked || http1Selected}
                          >
                            <SelectValue />
                          </SelectTrigger>
                        </FormControl>
                        <SelectContent alignItemWithTrigger={false}>
                          <SelectGroup>
                            {HTTP2_SHARD_ITEMS.map((item) => (
                              <SelectItem key={item.value} value={item.value}>
                                {item.label}
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                      <FormDescription>
                        {http1Selected
                          ? t(
                              'HTTP/2 connection shards are unavailable when HTTP/1.1 is selected.'
                            )
                          : t(
                              'Spread HTTP/2 traffic across multiple reusable connections to the same upstream origin (1-8).'
                            )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )
                }}
              />

              <FormField
                control={props.control}
                name='tls_insecure_skip_verify'
                render={({ field }) => (
                  <FormItem className='flex items-center justify-between px-4 py-3'>
                    <div className='space-y-0.5'>
                      <FormLabel>
                        {t('Skip Upstream TLS Verification')}
                      </FormLabel>
                      <FormDescription>
                        {t(
                          'Accept upstream certificates that fail validation, such as self-signed ones. Only enable for trusted internal upstreams.'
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
            </fieldset>
          </>
        )}
      </ChannelConfigurationBlockCard>

      {MODEL_FETCHABLE_TYPES.has(props.currentType) && (
        <ChannelConfigurationBlockCard
          block='upstreamModelDetection'
          control={props.control}
          ariaLabel={t('Upstream Model Detection Settings')}
          className='flex flex-col gap-4'
        >
          {(status) => (
            <>
              <CardHeading
                title={t('Upstream Model Detection Settings')}
                status={status}
                icon={<RefreshCw className='h-4 w-4' />}
                iconTone='info'
              />
              <fieldset
                disabled={props.sensitiveLocked}
                className='space-y-4 disabled:opacity-60'
              >
                <div className='divide-border space-y-0 divide-y border-y'>
                  <FormField
                    control={props.control}
                    name='upstream_model_update_check_enabled'
                    render={({ field }) => (
                      <FormItem className='flex items-center justify-between px-4 py-3'>
                        <div className='space-y-0.5'>
                          <FormLabel>
                            {t('Upstream Model Update Check')}
                          </FormLabel>
                          <FormDescription>
                            {t('Periodically check for upstream model changes')}
                          </FormDescription>
                          <FormMessage />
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
                  <FormField
                    control={props.control}
                    name='upstream_model_update_auto_sync_enabled'
                    render={({ field }) => (
                      <FormItem className='flex items-center justify-between px-4 py-3'>
                        <div className='space-y-0.5'>
                          <FormLabel>
                            {t('Auto Sync Upstream Models')}
                          </FormLabel>
                          <FormDescription>
                            {t(
                              'Automatically sync model list when upstream changes are detected'
                            )}
                          </FormDescription>
                        </div>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            disabled={
                              props.sensitiveLocked ||
                              !upstreamModelUpdateCheckEnabled
                            }
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </FormItem>
                    )}
                  />
                </div>
                <FormField
                  control={props.control}
                  name='upstream_model_update_ignored_models'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Ignored upstream models')}</FormLabel>
                      <FormControl>
                        <Input
                          placeholder={t(
                            'e.g., gpt-4.1-nano,regex:^claude-.*$,regex:^sora-.*$'
                          )}
                          {...field}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Comma-separated exact model names. Prefix with regex: to ignore by regular expression.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <div className='text-muted-foreground space-y-2 border-t pt-3 text-xs'>
                  <div>
                    <span className='text-foreground font-medium'>
                      {t('Last check time')}:
                    </span>{' '}
                    {formatUnixTime(upstreamUpdateMeta.lastCheckTime)}
                  </div>
                  <div>
                    <span className='text-foreground font-medium'>
                      {t('Last detected addable models')}:
                    </span>{' '}
                    {upstreamUpdateMeta.detectedModels.length === 0 ? (
                      t('None')
                    ) : (
                      <>
                        <span className='break-all'>
                          {upstreamDetectedModelsPreview.join(', ')}
                        </span>
                        {upstreamDetectedModelsOmittedCount > 0 && (
                          <span className='ml-1'>
                            {t('({{total}} total, {{omit}} omitted)', {
                              total: upstreamUpdateMeta.detectedModels.length,
                              omit: upstreamDetectedModelsOmittedCount,
                            })}
                          </span>
                        )}
                      </>
                    )}
                  </div>
                </div>
              </fieldset>
            </>
          )}
        </ChannelConfigurationBlockCard>
      )}

      <ChannelConfigurationBlockCard
        block='internalNotes'
        control={props.control}
        ariaLabel={t('Internal Notes')}
        className='flex flex-col gap-4'
      >
        {(status) => (
          <>
            <SubHeading
              title={t('Internal Notes')}
              status={status}
              icon={<FileText className='h-3.5 w-3.5' />}
              iconTone='chart-3'
            />
            <div className='grid gap-4 sm:grid-cols-2'>
              <FormField
                control={props.control}
                name='tag'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Tag')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t(FIELD_PLACEHOLDERS.TAG)}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.TAG)}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={props.control}
                name='remark'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Remark')}</FormLabel>
                    <FormControl>
                      <Textarea
                        placeholder={t(FIELD_PLACEHOLDERS.REMARK)}
                        rows={2}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.REMARK)}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>
          </>
        )}
      </ChannelConfigurationBlockCard>
    </>
  )
}
