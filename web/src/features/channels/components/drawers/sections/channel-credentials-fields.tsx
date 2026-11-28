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
import { useQueryClient } from '@tanstack/react-query'
import { Copy, Eye, EyeOff, Loader2, RefreshCw, Trash2 } from 'lucide-react'
import { type ReactNode, useCallback, useMemo, useState } from 'react'
import { type UseFormReturn, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription } from '@/components/ui/alert'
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
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import { refreshCodexCredential } from '../../../api'
import { ADD_MODE_OPTIONS, FIELD_DESCRIPTIONS } from '../../../constants'
import {
  channelsQueryKeys,
  deduplicateKeys,
  type ChannelFormValues,
} from '../../../lib'
import { getChannelKeyPlaceholder } from '../channel-mutate-helpers'
import { ChannelAuthSection } from './channel-auth-section'

type ChannelCredentialsFieldsProps = {
  form: UseFormReturn<ChannelFormValues>
  channelId: number | null
  isEditing: boolean
  isMultiKeyChannel: boolean
  isBatchMode: boolean
  multiKeyMode: string | undefined
  supportsMultiKeyAddMode: boolean
  currentType: number
  sensitiveLocked: boolean
  canRevealChannelKey: boolean
  channelKey: string | null
  isChannelKeyLoading: boolean
  isVerificationActive: boolean
  onRevealKey: () => void
}

export function ChannelCredentialsFields(props: ChannelCredentialsFieldsProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { copyToClipboard } = useCopyToClipboard()
  const [hiddenDisclosedKey, setHiddenDisclosedKey] = useState<string | null>(
    null
  )
  const [isCodexCredentialRefreshing, setIsCodexCredentialRefreshing] =
    useState(false)

  const [awsKeyType, keyMode, multiKeyType] = useWatch({
    control: props.form.control,
    name: ['aws_key_type', 'key_mode', 'multi_key_type'] as const,
  })

  const addModeOptions = useMemo(
    () =>
      props.supportsMultiKeyAddMode
        ? ADD_MODE_OPTIONS
        : ADD_MODE_OPTIONS.filter((option) => option.value === 'single'),
    [props.supportsMultiKeyAddMode]
  )

  const isDisclosedKeyVisible =
    Boolean(props.channelKey) && hiddenDisclosedKey !== props.channelKey

  const handleDeduplicateKeys = () => {
    const currentKey = props.form.getValues('key')
    if (!currentKey || currentKey.trim() === '') {
      toast.info(t('Please enter keys first'))
      return
    }

    const result = deduplicateKeys(currentKey)

    if (result.removedCount === 0) {
      toast.info(t('No duplicate keys found'))
    } else {
      props.form.setValue('key', result.deduplicatedText)
      toast.success(
        t(
          'Removed {{removed}} duplicate key(s). Before: {{before}}, After: {{after}}',
          {
            removed: result.removedCount,
            before: result.beforeCount,
            after: result.afterCount,
          }
        )
      )
    }
  }

  const handleRefreshCodexCredential = useCallback(async () => {
    if (!props.channelId) return
    setIsCodexCredentialRefreshing(true)
    try {
      const res = await refreshCodexCredential(props.channelId)
      if (!res.success) {
        throw createServerError(res, t('Failed to refresh credential'))
      }
      toast.success(t('Credential refreshed'))
      queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.detail(props.channelId),
      })
    } catch (error) {
      handleServerError(error, t('Refresh failed'))
    } finally {
      setIsCodexCredentialRefreshing(false)
    }
  }, [props.channelId, queryClient, t])

  return (
    <ChannelAuthSection>
      {!props.isEditing && (
        <FormField
          control={props.form.control}
          name='multi_key_mode'
          render={({ field }) => (
            <FormItem className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
              <FormLabel className='text-muted-foreground text-xs font-medium'>
                {t('Add Mode')}
              </FormLabel>
              <Select
                disabled={props.sensitiveLocked}
                items={addModeOptions.map((option) => ({
                  value: option.value,
                  label: t(option.label),
                }))}
                onValueChange={field.onChange}
                value={field.value}
              >
                <FormControl>
                  <SelectTrigger size='sm' className='w-full sm:w-56'>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {addModeOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {t(option.label)}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FormMessage />
            </FormItem>
          )}
        />
      )}

      <FormField
        control={props.form.control}
        name='key'
        render={({ field }) => {
          const keyPlaceholder = getChannelKeyPlaceholder({
            isEditing: props.isEditing,
            currentType: props.currentType,
            awsKeyType,
            isBatchMode: props.isBatchMode,
            t,
          })

          let keyDescription: ReactNode = t(FIELD_DESCRIPTIONS.KEY)
          if (props.isEditing) {
            let keyModeDescription = t(
              'Append mode: New keys will be added to the end of the existing key list'
            )
            if (keyMode === 'replace') {
              keyModeDescription = t(
                'Replace mode: Will completely replace all existing keys'
              )
            }
            keyDescription = (
              <>
                {t(
                  'Enter new key to update, or leave empty to keep current key'
                )}
                {props.isMultiKeyChannel && (
                  <span className='text-warning mt-1 block'>
                    {keyModeDescription}
                  </span>
                )}
              </>
            )
          } else if (props.isBatchMode) {
            keyDescription = t('Enter one API key per line for batch creation')
          }

          return (
            <FormItem>
              <FormLabel required>{t('API Key')}</FormLabel>
              <FormControl>
                <Textarea
                  placeholder={keyPlaceholder}
                  rows={props.isBatchMode ? 8 : 4}
                  {...field}
                />
              </FormControl>
              <FormDescription>
                <span className='flex flex-col gap-2'>
                  <span>{keyDescription}</span>
                  {!props.isEditing && props.isBatchMode && (
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={handleDeduplicateKeys}
                      className='w-fit'
                    >
                      <Trash2 className='mr-2 h-4 w-4' />
                      {t('Remove Duplicates')}
                    </Button>
                  )}
                </span>
              </FormDescription>
              {props.isEditing && props.canRevealChannelKey && (
                <div className='border-border/60 mt-4 flex flex-col gap-3 border-y border-dashed py-4'>
                  <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
                    <div>
                      <p className='text-sm font-medium'>{t('Current key')}</p>
                      <p className='text-dim text-[12.5px]'>
                        {t('Verification required to reveal the saved key.')}
                      </p>
                    </div>
                    <div className='flex items-center gap-2'>
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={props.onRevealKey}
                        disabled={
                          props.isChannelKeyLoading ||
                          props.isVerificationActive
                        }
                      >
                        {props.isChannelKeyLoading ||
                        props.isVerificationActive ? (
                          <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                        ) : (
                          <Eye className='mr-2 h-4 w-4' />
                        )}
                        {t('Reveal key')}
                      </Button>
                      {props.channelKey && (
                        <Button
                          type='button'
                          variant='ghost'
                          size='sm'
                          onClick={() =>
                            setHiddenDisclosedKey((prev) =>
                              prev === props.channelKey
                                ? null
                                : props.channelKey
                            )
                          }
                        >
                          {isDisclosedKeyVisible ? (
                            <EyeOff className='mr-2 h-4 w-4' />
                          ) : (
                            <Eye className='mr-2 h-4 w-4' />
                          )}
                          {isDisclosedKeyVisible ? t('Hide') : t('Show')}
                        </Button>
                      )}
                      <Button
                        type='button'
                        variant='ghost'
                        size='sm'
                        onClick={async () => {
                          if (props.channelKey) {
                            await copyToClipboard(props.channelKey)
                          }
                        }}
                        disabled={!props.channelKey}
                      >
                        <Copy className='mr-2 h-4 w-4' />
                        {t('Copy')}
                      </Button>
                    </div>
                  </div>
                  <Input
                    readOnly
                    type={
                      props.channelKey && !isDisclosedKeyVisible
                        ? 'password'
                        : 'text'
                    }
                    value={props.channelKey ?? ''}
                    placeholder={t('Hidden — verify to reveal')}
                    className='font-mono'
                  />
                </div>
              )}
              <FormMessage />
            </FormItem>
          )
        }}
      />

      {props.currentType === 57 && (
        <div className='border-border/60 flex flex-col gap-3 border-y py-4'>
          <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
            <div className='text-dim text-[12.5px]'>
              {t('Codex channels use an OAuth JSON credential as the key.')}
            </div>
            <div className='flex flex-wrap items-center gap-2'>
              {props.isEditing && props.channelId && (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={handleRefreshCodexCredential}
                  disabled={
                    props.sensitiveLocked || isCodexCredentialRefreshing
                  }
                >
                  {isCodexCredentialRefreshing ? (
                    <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                  ) : (
                    <RefreshCw className='mr-2 h-4 w-4' />
                  )}
                  {isCodexCredentialRefreshing
                    ? t('Refreshing...')
                    : t('Refresh credential')}
                </Button>
              )}
            </div>
          </div>
          <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
            <AlertDescription>
              {t(
                "Disclaimer: Personal use only. Do not distribute or share any credentials. This channel has prerequisites and requires prior setup; use it only if you understand the flow and risks, and comply with OpenAI's terms and policies. Credentials and configuration are for Codex CLI integration only, and are not intended for any other client, platform, or channel."
              )}
            </AlertDescription>
          </Alert>
        </div>
      )}

      {props.isEditing && props.isMultiKeyChannel && (
        <FormField
          control={props.form.control}
          name='key_mode'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Key Update Mode')}</FormLabel>
              <Select
                disabled={props.sensitiveLocked}
                items={[
                  {
                    value: 'append',
                    label: t('Append to existing keys'),
                  },
                  {
                    value: 'replace',
                    label: t('Replace all existing keys'),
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
                    <SelectItem value='append'>
                      {t('Append to existing keys')}
                    </SelectItem>
                    <SelectItem value='replace'>
                      {t('Replace all existing keys')}
                    </SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FormDescription>
                {field.value === 'replace'
                  ? t('Replace mode: Will completely replace all existing keys')
                  : t(
                      'Append mode: New keys will be added to the end of the existing key list'
                    )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}

      {(props.isMultiKeyChannel ||
        (!props.isEditing && props.multiKeyMode === 'multi_to_single')) && (
        <FormField
          control={props.form.control}
          name='multi_key_type'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Multi-Key Strategy')}</FormLabel>
              <Select
                disabled={props.sensitiveLocked}
                items={[
                  {
                    value: 'random',
                    label: t('Random'),
                  },
                  {
                    value: 'polling',
                    label: t('Polling'),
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
                    <SelectItem value='random'>{t('Random')}</SelectItem>
                    <SelectItem value='polling'>{t('Polling')}</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FormDescription>
                {multiKeyType === 'polling' ? (
                  <span className='text-warning'>
                    {t(
                      'Polling mode requires Redis and memory cache, otherwise performance will be significantly degraded'
                    )}
                  </span>
                ) : (
                  t('Randomly select a key from the pool for each request')
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </ChannelAuthSection>
  )
}
