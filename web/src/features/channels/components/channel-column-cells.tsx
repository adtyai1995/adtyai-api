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
import { useContext, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StatusBadge } from '@/components/status-badge'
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
import { MODEL_FETCHABLE_TYPES } from '../constants'
import { useChannelPermissions } from '../hooks/use-channel-permissions'
import {
  channelsQueryKeys,
  createChannelFieldUpdateScheduler,
  handleUpdateChannelField,
  handleUpdateTagField,
  isTagAggregateRow,
  type TagRow,
} from '../lib'
import { parseUpstreamUpdateMeta } from '../lib/upstream-update-utils'
import type { Channel } from '../types'
import { ChannelRowActionsLayoutContext } from './channel-row-actions-context'
import { useChannels } from './channels-provider'
import { NumericSpinnerInput } from './numeric-spinner-input'

const MAX_INLINE_USAGE_CHARS = 8
export const SENSITIVE_MASK = '••••'

/**
 * Upstream update tags (+N / -N) shown on channel name for model-fetchable channels
 */
export function UpstreamUpdateTags({ channel }: { channel: Channel }) {
  const { upstream, setCurrentRow } = useChannels()
  const { canWrite } = useChannelPermissions()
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
          className={canWrite ? 'cursor-pointer' : undefined}
          onClick={
            canWrite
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
          className={canWrite ? 'cursor-pointer' : undefined}
          onClick={
            canWrite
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

function TagFieldCell({
  channel,
  field,
  min,
}: {
  channel: TagRow
  field: 'priority' | 'weight'
  min: number
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { canWrite } = useChannelPermissions()
  const currentValue = field === 'priority' ? channel.priority : channel.weight
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [pendingValue, setPendingValue] = useState<number | null>(null)
  const tag = channel.tag || ''
  const channelCount = channel.children?.length || 0

  const desc =
    field === 'priority'
      ? t(
          'This will update the priority to {{value}} for all {{count}} channel(s) with tag "{{tag}}". Continue?',
          { value: pendingValue, count: channelCount, tag }
        )
      : t(
          'This will update the weight to {{value}} for all {{count}} channel(s) with tag "{{tag}}". Continue?',
          { value: pendingValue, count: channelCount, tag }
        )

  return (
    <>
      <NumericSpinnerInput
        value={currentValue ?? 0}
        disabled={!canWrite}
        onChange={(value) => {
          if (!canWrite) return
          setPendingValue(value)
          setConfirmOpen(true)
        }}
        min={min}
      />
      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t('Confirm Batch Update')}
        desc={desc}
        confirmText={t('Update')}
        disabled={!canWrite}
        handleConfirm={() => {
          if (canWrite && pendingValue !== null) {
            handleUpdateTagField(tag, field, pendingValue, queryClient)
          }
          setConfirmOpen(false)
        }}
      />
    </>
  )
}

function ChannelFieldCell({
  channelId,
  value,
  field,
  min,
}: {
  channelId: number
  value: number | null | undefined
  field: 'priority' | 'weight'
  min: number
}) {
  const queryClient = useQueryClient()
  const { canWrite } = useChannelPermissions()
  const fieldUpdateScheduler = useMemo(
    () =>
      createChannelFieldUpdateScheduler((nextValue) => {
        if (!canWrite) return
        void handleUpdateChannelField(channelId, field, nextValue, queryClient)
      }),
    [canWrite, channelId, field, queryClient]
  )

  useEffect(() => () => fieldUpdateScheduler.flush(), [fieldUpdateScheduler])

  return (
    <NumericSpinnerInput
      value={value ?? 0}
      disabled={!canWrite}
      onChange={canWrite ? fieldUpdateScheduler.schedule : () => {}}
      onCommit={canWrite ? fieldUpdateScheduler.flush : undefined}
      min={min}
    />
  )
}

/**
 * Priority cell component with inline editing
 */
export function PriorityCell({ channel }: { channel: Channel }) {
  if (isTagAggregateRow(channel)) {
    return <TagFieldCell channel={channel} field='priority' min={-999} />
  }

  return (
    <ChannelFieldCell
      channelId={channel.id}
      value={channel.priority}
      field='priority'
      min={-999}
    />
  )
}

/**
 * Weight cell component with inline editing
 */
export function WeightCell({ channel }: { channel: Channel }) {
  if (isTagAggregateRow(channel)) {
    return <TagFieldCell channel={channel} field='weight' min={0} />
  }

  return (
    <ChannelFieldCell
      channelId={channel.id}
      value={channel.weight}
      field='weight'
      min={0}
    />
  )
}

function formatSupplyCost(value: number | null | undefined) {
  return value == null ? '' : `${value.toFixed(3)}x`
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
  const discard = () => {
    setDraft(null)
    setInvalid(false)
  }
  const commit = async () => {
    if (draft === null || saving) return
    const raw = draft.trim()
    const value = raw === '' ? null : Number(raw.replace(/x$/i, ''))
    if (
      value !== null &&
      (!/^(?:\d+(?:\.\d{0,3})?|\.\d{1,3})x?$/i.test(raw) ||
        !Number.isFinite(value))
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
        await updateChannel(channel.id, { supply_cost_multiplier: value })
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
      aria-label={t('Supply cost')}
      aria-invalid={invalid}
      title={invalid ? invalidMessage : undefined}
      type='text'
      inputMode='decimal'
      className='h-7 w-20 max-w-full px-1.5 text-xs tabular-nums md:text-xs'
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
  const { canWrite } = useChannelPermissions()
  const { sensitiveVisible } = useChannels()
  if (isTagAggregateRow(channel)) {
    return <span className='text-muted-foreground'>-</span>
  }
  if (!sensitiveVisible) return <span>{SENSITIVE_MASK}</span>
  if (!canWrite) {
    return (
      <span className='tabular-nums'>
        {formatSupplyCost(channel.supply_cost_multiplier)}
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
