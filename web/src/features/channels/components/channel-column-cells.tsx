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
import { useContext, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuotaWithCurrency, getCurrencyLabel } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { updateChannel } from '../api'
import { CHANNEL_SOURCE_OPTIONS, MODEL_FETCHABLE_TYPES } from '../constants'
import { useChannelPermissions } from '../hooks/use-channel-permissions'
import {
  channelRequiresTaskPluginBind,
  channelsQueryKeys,
  isTagAggregateRow,
} from '../lib'
import { parseUpstreamUpdateMeta } from '../lib/upstream-update-utils'
import type { Channel } from '../types'
import { ChannelRowActionsLayoutContext } from './channel-row-actions-context'
import { useChannels } from './channels-provider'

const MAX_INLINE_USAGE_CHARS = 8
export const SENSITIVE_MASK = '••••'

/**
 * Upstream update tags (+N / -N) shown on channel name for model-fetchable channels
 */
export function UpstreamUpdateTags({ channel }: { channel: Channel }) {
  const { upstream, setCurrentRow } = useChannels()
  const { canWrite, canBindTaskPlugin } = useChannelPermissions()
  const canEditChannel =
    canWrite &&
    (!channelRequiresTaskPluginBind(channel) || Boolean(canBindTaskPlugin))
  if (!MODEL_FETCHABLE_TYPES.has(channel.type)) {
    return null
  }

  const meta = parseUpstreamUpdateMeta(channel.settings)
  if (!meta.enabled) {
    return null
  }

  const addCount = meta.pendingAddModels.length
  const removeCount = meta.pendingRemoveModels.length
  if (addCount === 0 && removeCount === 0) {
    return null
  }

  return (
    <div className='flex items-center gap-0.5'>
      {addCount > 0 && (
        <StatusBadge
          label={`+${addCount}`}
          variant='success'
          size='sm'
          copyable={false}
          className={canEditChannel ? 'cursor-pointer' : undefined}
          onClick={
            canEditChannel
              ? (e: React.MouseEvent) => {
                  e.stopPropagation()
                  setCurrentRow(channel)
                  upstream.openModal(
                    channel,
                    meta.pendingAddModels,
                    meta.pendingRemoveModels,
                    'add'
                  )
                }
              : undefined
          }
        />
      )}
      {removeCount > 0 && (
        <StatusBadge
          label={`-${removeCount}`}
          variant='danger'
          size='sm'
          copyable={false}
          className={canEditChannel ? 'cursor-pointer' : undefined}
          onClick={
            canEditChannel
              ? (e: React.MouseEvent) => {
                  e.stopPropagation()
                  setCurrentRow(channel)
                  upstream.openModal(
                    channel,
                    meta.pendingAddModels,
                    meta.pendingRemoveModels,
                    'remove'
                  )
                }
              : undefined
          }
        />
      )}
    </div>
  )
}

function formatSupplyCost(value: number | null | undefined) {
  return value == null ? '' : `${value.toFixed(3)}x`
}

export function ChannelSourceCell({ channel }: { channel: Channel }) {
  const { t } = useTranslation()
  const { canWrite, canBindTaskPlugin } = useChannelPermissions()
  const canEditChannel =
    canWrite &&
    (!channelRequiresTaskPluginBind(channel) || Boolean(canBindTaskPlugin))
  const { setCurrentRow, setOpen } = useChannels()
  if (isTagAggregateRow(channel)) {
    return <span className='text-muted-foreground'>-</span>
  }
  const source = CHANNEL_SOURCE_OPTIONS.find(
    (option) => option.value === channel.channel_source
  )
  if (source) return <span>{t(source.label)}</span>
  if (!canEditChannel) {
    return <span className='text-muted-foreground'>{t('Not set')}</span>
  }
  return (
    <Button
      variant='link'
      className='h-auto p-0 text-xs'
      onClick={() => {
        setCurrentRow(channel)
        setOpen('update-channel')
      }}
    >
      {t('Set channel source')}
    </Button>
  )
}

function SupplyCostInput({ channel }: { channel: Channel }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState<string | null>(null)
  const [invalid, setInvalid] = useState(false)
  const [saving, setSaving] = useState(false)
  const saved = channel.supply_cost_multiplier ?? null
  const invalidMessage = t(
    'Enter a non-negative multiplier with up to three decimal places.'
  )
  const requiredMessage = t('Supply cost multiplier is required.')
  const discard = () => {
    setDraft(null)
    setInvalid(false)
  }
  const commit = async () => {
    if (draft === null || saving) return
    const raw = draft.trim()
    if (!raw) {
      setInvalid(true)
      toast.error(requiredMessage)
      return
    }
    const value = Number(raw.replace(/x$/i, ''))
    if (
      !/^(?:\d+(?:\.\d{0,3})?|\.\d{1,3})x?$/i.test(raw) ||
      !Number.isFinite(value)
    ) {
      setInvalid(true)
      toast.error(invalidMessage)
      return
    }
    if (value === saved) {
      discard()
      return
    }

    setSaving(true)
    try {
      requireServerSuccess(
        await updateChannel(channel.id, {
          channel_source: channel.channel_source,
          supply_cost_multiplier: value,
        })
      )
      await queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
      discard()
    } catch (error) {
      handleServerError(error, t('Failed to update channel'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Input
      aria-label={t('Supply cost multiplier')}
      aria-invalid={invalid}
      required
      title={invalid ? invalidMessage : undefined}
      type='text'
      inputMode='decimal'
      className='h-7 w-20 max-w-full px-1.5 text-xs tabular-nums md:text-xs'
      placeholder={t('Not set')}
      value={draft ?? formatSupplyCost(saved)}
      disabled={saving}
      onChange={(event) => {
        setDraft(event.target.value)
        setInvalid(false)
      }}
      onFocus={(event) => event.target.select()}
      onBlur={() => void commit()}
      onKeyDown={(event) => {
        if (event.key === 'Enter') {
          event.preventDefault()
          event.currentTarget.blur()
        } else if (event.key === 'Escape') {
          event.preventDefault()
          discard()
        }
      }}
    />
  )
}

export function SupplyCostCell({ channel }: { channel: Channel }) {
  const { t } = useTranslation()
  const { canWrite, canBindTaskPlugin } = useChannelPermissions()
  const canEditChannel =
    canWrite &&
    (!channelRequiresTaskPluginBind(channel) || Boolean(canBindTaskPlugin))
  const { sensitiveVisible } = useChannels()
  if (isTagAggregateRow(channel)) {
    return <span className='text-muted-foreground'>-</span>
  }
  if (!sensitiveVisible) return <span>{SENSITIVE_MASK}</span>
  if (!canEditChannel || !channel.channel_source) {
    return (
      <span className='tabular-nums'>
        {formatSupplyCost(channel.supply_cost_multiplier) || t('Not set')}
      </span>
    )
  }
  return <SupplyCostInput key={channel.id} channel={channel} />
}

export function UsedQuotaCell({ channel }: { channel: Channel }) {
  const { t, i18n } = useTranslation()
  const layout = useContext(ChannelRowActionsLayoutContext)
  const { sensitiveVisible } = useChannels()
  const usedQuota = channel.used_quota ?? 0
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const showSymbol = layout !== 'card'
  const suffix = getCurrencyLabel() === 'Tokens' ? ' Tokens' : ''
  const full =
    formatQuotaWithCurrency(usedQuota, {
      digitsLarge: 2,
      digitsSmall: 4,
      abbreviate: true,
      showSymbol,
    }) + suffix
  const display =
    full.length > MAX_INLINE_USAGE_CHARS
      ? formatQuotaWithCurrency(usedQuota, {
          compact: true,
          locale,
          showSymbol,
        }) + suffix
      : full

  return (
    <TooltipProvider>
      <Tooltip>
        <TooltipTrigger
          render={
            <StatusBadge
              label={sensitiveVisible ? display : SENSITIVE_MASK}
              variant='neutral'
              size='sm'
              copyable={false}
              showDot={false}
              className='-ml-1.5 cursor-help'
            />
          }
        />
        <TooltipContent>
          {t('Used:')} {sensitiveVisible ? full : SENSITIVE_MASK}
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}
