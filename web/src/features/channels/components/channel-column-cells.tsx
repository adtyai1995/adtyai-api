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
import { lazy, Suspense, useContext, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatCurrencyFromUSD,
  formatQuotaWithCurrency,
  getCurrencyLabel,
} from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import { getCodexUsage, updateChannelBalance } from '../api'
import { MODEL_FETCHABLE_TYPES } from '../constants'
import { useChannelPermissions } from '../hooks/use-channel-permissions'
import {
  channelsQueryKeys,
  createChannelFieldUpdateScheduler,
  getBalanceVariant,
  handleUpdateChannelField,
  handleUpdateTagField,
  isTagAggregateRow,
  type TagRow,
} from '../lib'
import { parseUpstreamUpdateMeta } from '../lib/upstream-update-utils'
import type { Channel } from '../types'
import { ChannelRowActionsLayoutContext } from './channel-row-actions-context'
import { useChannels } from './channels-provider'
import type { CodexUsageDialogData } from './dialogs/codex-usage-dialog'
import { NumericSpinnerInput } from './numeric-spinner-input'

const BalanceQueryDialog = lazy(() =>
  import('./dialogs/balance-query-dialog').then((m) => ({
    default: m.BalanceQueryDialog,
  }))
)
const CodexUsageDialog = lazy(() =>
  import('./dialogs/codex-usage-dialog').then((m) => ({
    default: m.CodexUsageDialog,
  }))
)

/**
 * Inline balance/used values longer than this switch to locale-aware compact
 * notation (e.g. "$28万"); the precise value stays available in the tooltip.
 */
const MAX_INLINE_BALANCE_CHARS = 8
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

/**
 * Balance cell component with click to update
 */
export function BalanceCell({ channel }: { channel: Channel }) {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const layout = useContext(ChannelRowActionsLayoutContext)
  const { sensitiveVisible, setCurrentRow } = useChannels()
  const { canOperate } = useChannelPermissions()
  const isTagRow = isTagAggregateRow(channel)
  const balance = channel.balance || 0
  const usedQuota = channel.used_quota || 0
  const [isUpdating, setIsUpdating] = useState(false)
  const [rawBalanceResponse, setRawBalanceResponse] = useState<string | null>(
    null
  )
  const [codexUsageOpen, setCodexUsageOpen] = useState(false)
  const [codexUsageResponse, setCodexUsageResponse] =
    useState<CodexUsageDialogData | null>(null)
  const currencyLabel = getCurrencyLabel()
  const tokenSuffix = currencyLabel === 'Tokens' ? ' Tokens' : ''
  const withSuffix = (value: string) =>
    tokenSuffix && value !== '-' ? `${value}${tokenSuffix}` : value

  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const balanceFormatOptions = {
    digitsLarge: 2,
    digitsSmall: 4,
    abbreviate: false,
    showSymbol: layout !== 'card',
  } as const
  // Precise values are kept for the tooltip; long values are shown compactly inline.
  const usedFull = withSuffix(
    formatQuotaWithCurrency(usedQuota, {
      digitsLarge: 2,
      digitsSmall: 4,
      abbreviate: true,
      showSymbol: layout !== 'card',
    })
  )
  const remainingFull = withSuffix(
    formatCurrencyFromUSD(balance, balanceFormatOptions)
  )
  const usedDisplay =
    usedFull.length > MAX_INLINE_BALANCE_CHARS
      ? withSuffix(
          formatQuotaWithCurrency(usedQuota, {
            compact: true,
            locale,
            showSymbol: layout !== 'card',
          })
        )
      : usedFull
  const remainingDisplay =
    remainingFull.length > MAX_INLINE_BALANCE_CHARS
      ? withSuffix(
          formatCurrencyFromUSD(balance, {
            compact: true,
            locale,
            showSymbol: layout !== 'card',
          })
        )
      : remainingFull
  const usedLabel = `${t('Used:')} ${usedFull}`
  const remainingLabel = `${t('Remaining:')} ${remainingFull}`
  const maskedUsedLabel = `${t('Used:')} ${SENSITIVE_MASK}`
  const maskedRemainingLabel = `${t('Remaining:')} ${SENSITIVE_MASK}`

  // Tag row: only show cumulative used quota
  if (isTagRow) {
    return (
      <TooltipProvider>
        <Tooltip>
          <TooltipTrigger
            render={
              <StatusBadge
                label={
                  sensitiveVisible
                    ? `${t('Used:')} ${usedDisplay}`
                    : maskedUsedLabel
                }
                variant='neutral'
                size='sm'
                copyable={false}
                showDot={false}
                className='-ml-1.5 cursor-help'
              />
            }
          />
          <TooltipContent>
            <p>{sensitiveVisible ? usedLabel : maskedUsedLabel}</p>
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
    )
  }

  // Regular channel row: show used and remaining with click to update
  const variant = getBalanceVariant(balance)

  const handleClickUpdate = async () => {
    if (!canOperate || isUpdating) {
      return
    }

    setIsUpdating(true)
    if (channel.type === 57) {
      try {
        const res = await getCodexUsage(channel.id)
        if (!res.success) {
          throw createServerError(res, t('Failed to fetch usage'))
        }
        setCodexUsageResponse(res)
        setCodexUsageOpen(true)
      } catch (error) {
        handleServerError(error, t('Failed to fetch usage'))
      } finally {
        setIsUpdating(false)
      }
      return
    }

    try {
      const response = await updateChannelBalance(channel.id)
      if (response.success && response.balance !== undefined) {
        toast.success(
          t('Balance updated: {{balance}}', {
            balance: formatCurrencyFromUSD(response.balance, {
              digitsLarge: 2,
              digitsSmall: 4,
              abbreviate: false,
            }),
          })
        )
        void queryClient.invalidateQueries({
          queryKey: channelsQueryKeys.lists(),
        })
      } else if (response.success && response.raw_response !== undefined) {
        setCurrentRow(channel)
        setRawBalanceResponse(response.raw_response)
      } else {
        handleServerError(response, t('Failed to update balance'))
      }
    } catch (error: unknown) {
      handleServerError(error, t('Failed to update balance'))
    } finally {
      setIsUpdating(false)
    }
  }
  let remainingBadgeLabel = sensitiveVisible ? remainingDisplay : SENSITIVE_MASK
  if (sensitiveVisible && isUpdating) {
    remainingBadgeLabel = t('Updating...')
  } else if (sensitiveVisible && channel.type === 57) {
    remainingBadgeLabel = t('Account Info')
  }
  let remainingTooltipLabel = remainingLabel
  if (!sensitiveVisible) {
    remainingTooltipLabel = maskedRemainingLabel
  } else if (channel.type === 57) {
    remainingTooltipLabel = canOperate
      ? t('Click to view Codex usage')
      : t('No permission to perform this action')
  }
  let remainingBadgeVariant: StatusBadgeProps['variant'] = variant
  if (channel.type === 57) {
    remainingBadgeVariant = 'info'
  } else if (isUpdating) {
    remainingBadgeVariant = 'neutral'
  }
  const remainingBadge = (
    <StatusBadge
      label={remainingBadgeLabel}
      variant={remainingBadgeVariant}
      size='sm'
      copyable={false}
      showDot={false}
      className={canOperate ? 'cursor-pointer' : 'cursor-default opacity-80'}
      onClick={canOperate ? handleClickUpdate : undefined}
    />
  )

  return (
    <TooltipProvider>
      <div className='-ml-1.5 flex items-center gap-1'>
        <Tooltip>
          <TooltipTrigger
            render={
              <StatusBadge
                label={sensitiveVisible ? usedDisplay : SENSITIVE_MASK}
                variant='neutral'
                size='sm'
                copyable={false}
                showDot={false}
                className='cursor-help'
              />
            }
          />
          <TooltipContent>
            <p>{sensitiveVisible ? usedLabel : maskedUsedLabel}</p>
          </TooltipContent>
        </Tooltip>
        <Tooltip>
          <TooltipTrigger render={remainingBadge} />
          <TooltipContent>
            <p>{remainingTooltipLabel}</p>
            {channel.type !== 57 && canOperate && (
              <p>{t('Click to update balance')}</p>
            )}
          </TooltipContent>
        </Tooltip>
      </div>

      {codexUsageOpen && (
        <Suspense fallback={null}>
          <CodexUsageDialog
            open={codexUsageOpen}
            onOpenChange={setCodexUsageOpen}
            channelName={channel.name}
            channelId={channel.id}
            channelDisplayName={sensitiveVisible ? undefined : SENSITIVE_MASK}
            channelDisplayId={sensitiveVisible ? undefined : SENSITIVE_MASK}
            response={codexUsageResponse}
            onRefresh={
              canOperate
                ? async () => {
                    if (isUpdating) {
                      return
                    }
                    setIsUpdating(true)
                    try {
                      const res = await getCodexUsage(channel.id)
                      if (!res.success) {
                        throw createServerError(res, t('Failed to fetch usage'))
                      }
                      setCodexUsageResponse(res)
                    } catch (error) {
                      handleServerError(error, t('Failed to fetch usage'))
                    } finally {
                      setIsUpdating(false)
                    }
                  }
                : undefined
            }
            isRefreshing={isUpdating}
          />
        </Suspense>
      )}
      {rawBalanceResponse !== null && (
        <Suspense fallback={null}>
          <BalanceQueryDialog
            initialRawResponse={rawBalanceResponse}
            open
            onOpenChange={(open) => {
              if (!open) {
                setRawBalanceResponse(null)
              }
            }}
          />
        </Suspense>
      )}
    </TooltipProvider>
  )
}
