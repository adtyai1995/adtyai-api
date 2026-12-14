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
import { GitBranch, KeyRound, Sparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { GroupBadge } from '@/components/group-badge'
import { StatusBadge } from '@/components/status-badge'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { pluginUsageSchema } from '@/features/pricing/lib/plugin-pricing'
import type { PricingModel } from '@/features/pricing/types'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { getUserAvatarFallback, getUserAvatarStyle } from '@/lib/avatar'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import type { UsageLog } from '../../data/schema'
import { logTokenName, parseLogOther, renderLogContent } from '../../lib/format'
import { isDisplayableLogType } from '../../lib/utils'
import { useUsageLogsContext } from '../usage-logs-provider'
import {
  buildDetailSegments,
  formatRatioCompact,
  getGroupRatio,
} from './detail-segments'

export function CommonLogChannelCell(props: { log: UsageLog }) {
  const { t } = useTranslation()
  const { name: groupName } = useGroupDisplay()
  const { sensitiveVisible, setAffinityTarget, setAffinityDialogOpen } =
    useUsageLogsContext()
  const { log } = props

  if (!isDisplayableLogType(log.type)) return null

  const other = parseLogOther(log.other)
  const affinity = other?.admin_info?.channel_affinity
  const rawUseChannel = other?.admin_info?.use_channel ?? []
  const useChannel = Array.isArray(rawUseChannel)
    ? rawUseChannel.map(String).filter(Boolean)
    : []
  const hasRetryChain = useChannel.length > 1
  const channelChain = hasRetryChain ? useChannel.join(' → ') : undefined
  const channelDisplay = log.channel_name
    ? `${log.channel_name} #${log.channel}`
    : `#${log.channel}`
  const channelIdDisplay = `#${log.channel}`
  const channelName = sensitiveVisible ? log.channel_name : '••••'
  const multiKeyIndex = other?.admin_info?.multi_key_index
  const showMultiKeyIndex =
    other?.admin_info?.is_multi_key === true &&
    typeof multiKeyIndex === 'number' &&
    Number.isFinite(multiKeyIndex)

  return (
    <Tooltip>
      <TooltipTrigger
        render={<div className='flex max-w-[160px] flex-col gap-0.5' />}
      >
        <div className='relative inline-flex w-fit items-center gap-1'>
          <StatusBadge
            label={channelIdDisplay}
            autoColor={String(log.channel)}
            copyText={String(log.channel)}
            size='sm'
            showDot={false}
            className='font-mono'
          />
          {showMultiKeyIndex && (
            <StatusBadge
              label={String(multiKeyIndex)}
              size='sm'
              showDot={false}
              copyable={false}
              variant='neutral'
              className='h-5 min-w-5 justify-center rounded-full px-1 font-mono text-xs'
              aria-label={`${t('Key')} ${multiKeyIndex}`}
            />
          )}
          {hasRetryChain && (
            <Popover>
              <PopoverTrigger
                render={
                  <button
                    type='button'
                    className='text-muted-foreground hover:text-foreground focus-visible:ring-ring inline-flex size-5 shrink-0 items-center justify-center rounded-full transition-colors focus-visible:ring-2 focus-visible:outline-none'
                    aria-label={t('Retry Chain')}
                    onClick={(e) => e.stopPropagation()}
                  />
                }
              >
                <GitBranch
                  className='text-warning size-3.5'
                  aria-hidden='true'
                />
              </PopoverTrigger>
              <PopoverContent side='top' align='start' className='w-64 text-xs'>
                <div className='flex flex-col gap-1'>
                  <p className='font-medium'>{t('Retry Chain')}</p>
                  <p className='text-muted-foreground font-mono break-all'>
                    {channelChain}
                  </p>
                </div>
              </PopoverContent>
            </Popover>
          )}
          {affinity && (
            <button
              type='button'
              className='text-warning absolute -top-1 -right-1 leading-none'
              aria-label={t('Channel Affinity')}
              onClick={(e) => {
                e.stopPropagation()
                setAffinityTarget({
                  rule_name: affinity.rule_name || '',
                  using_group:
                    affinity.using_group || affinity.selected_group || '',
                  key_hint: affinity.key_hint || '',
                  key_fp: affinity.key_fp || '',
                })
                setAffinityDialogOpen(true)
              }}
            >
              <Sparkles className='size-3 fill-current' aria-hidden='true' />
            </button>
          )}
        </div>
        {log.channel_name && (
          <span className='text-muted-foreground/70 truncate [font-family:var(--font-body)] !text-xs'>
            {channelName}
          </span>
        )}
      </TooltipTrigger>
      <TooltipContent>
        <div className='space-y-1'>
          <p>{sensitiveVisible ? channelDisplay : channelIdDisplay}</p>
          {channelChain && (
            <p className='text-muted-foreground text-xs'>
              {t('Chain')}: {channelChain}
            </p>
          )}
          {showMultiKeyIndex && (
            <p className='text-muted-foreground text-xs'>
              {t('Key')}: {multiKeyIndex}
            </p>
          )}
          {affinity && (
            <div className='border-t pt-1 text-xs'>
              <p className='font-medium'>{t('Channel Affinity')}</p>
              <p>
                {t('Rule')}: {affinity.rule_name || '-'}
              </p>
              <p>
                {t('Group')}:{' '}
                {(() => {
                  if (!sensitiveVisible) return '••••'
                  const raw = (
                    affinity.using_group ||
                    affinity.selected_group ||
                    ''
                  ).trim()
                  if (!raw) return '-'
                  return raw === 'auto' ? t('Auto') : groupName(raw)
                })()}
              </p>
            </div>
          )}
        </div>
      </TooltipContent>
    </Tooltip>
  )
}

export function CommonLogUserCell(props: { log: UsageLog }) {
  const { sensitiveVisible, setSelectedUserId, setUserInfoDialogOpen } =
    useUsageLogsContext()
  const currentUser = useAuthStore((state) => state.auth.user)
  const canReadUser = canAdmin(currentUser, ADTY_PERMISSIONS.USER_READ)
  const { log } = props

  if (!log.username) return null

  return (
    <button
      type='button'
      className='flex items-center gap-1.5 text-left'
      disabled={!canReadUser}
      onClick={(e) => {
        e.stopPropagation()
        if (
          !canAdmin(
            useAuthStore.getState().auth.user,
            ADTY_PERMISSIONS.USER_READ
          )
        ) {
          return
        }
        setSelectedUserId(log.user_id)
        setUserInfoDialogOpen(true)
      }}
    >
      <Avatar className='ring-border/60 size-6 ring-1 max-sm:hidden'>
        <AvatarFallback
          className={cn(
            'text-[11px] font-semibold',
            !sensitiveVisible && 'bg-muted text-muted-foreground'
          )}
          style={
            sensitiveVisible ? getUserAvatarStyle(log.username) : undefined
          }
        >
          {sensitiveVisible ? getUserAvatarFallback(log.username) : '•'}
        </AvatarFallback>
      </Avatar>
      <Tooltip>
        <TooltipTrigger
          render={
            <span className='text-muted-foreground max-w-[100px] truncate text-sm hover:underline' />
          }
        >
          {sensitiveVisible ? log.username : '••••'}
        </TooltipTrigger>
        {sensitiveVisible && log.username.length > 12 && (
          <TooltipContent side='top'>{log.username}</TooltipContent>
        )}
      </Tooltip>
    </button>
  )
}

export function CommonLogTokenCell(props: { log: UsageLog }) {
  const { t } = useTranslation()
  const { sensitiveVisible } = useUsageLogsContext()
  const { log } = props

  if (!isDisplayableLogType(log.type)) return null

  const tokenName = logTokenName(log, t)
  if (!tokenName) return null

  const other = parseLogOther(log.other)
  const displayName = sensitiveVisible ? tokenName : '••••'
  let group = log.group
  if (!group) group = other?.group || ''
  const groupRatio = getGroupRatio(other)

  return (
    <div className='flex max-w-[200px] flex-col gap-0.5'>
      <Tooltip>
        <TooltipTrigger render={<div className='max-w-full' />}>
          <StatusBadge
            label={displayName}
            icon={KeyRound}
            copyText={sensitiveVisible ? log.token_name : undefined}
            size='sm'
            showDot={false}
            className='border-border/60 bg-muted/30 text-foreground h-6 max-w-full gap-1.5 overflow-hidden rounded-md border px-2 py-0.5 [font-family:var(--font-body)]'
          />
        </TooltipTrigger>
        {sensitiveVisible && tokenName.length > 16 && (
          <TooltipContent side='top' className='max-w-xs break-all'>
            {tokenName}
          </TooltipContent>
        )}
      </Tooltip>
      {(group || groupRatio != null) && (
        <span className='block max-w-full truncate text-xs leading-none'>
          {group ? (
            <GroupBadge
              group={group}
              label={sensitiveVisible ? undefined : '••••'}
              type='text'
              size='sm'
              className='inline align-baseline text-xs leading-none [&>span]:leading-none'
            />
          ) : null}
          {group && groupRatio != null ? ' ' : null}
          {groupRatio != null ? (
            <span className='text-muted-foreground/60 relative top-px align-baseline tabular-nums'>
              {formatRatioCompact(groupRatio)}x
            </span>
          ) : null}
        </span>
      )}
    </div>
  )
}

export function CommonLogDetailsCell(props: {
  log: UsageLog
  isAdmin: boolean
  modelsByName: Map<string, PricingModel>
}) {
  const { t, i18n } = useTranslation()
  const { openDetailsLog } = useUsageLogsContext()
  const { log, isAdmin, modelsByName } = props
  const other = parseLogOther(log.other)

  const usageSchema = pluginUsageSchema(
    modelsByName.get(log.model_name),
    other?.admin_info?.task_plugin?.key
  )
  const segments = buildDetailSegments(
    log,
    other,
    t,
    isAdmin,
    i18n.language,
    usageSchema
  )
  const primary = segments[0]
  const hasMore = segments.length > 1
  let primaryTextClass = 'text-foreground'
  if (primary?.muted) {
    primaryTextClass = 'text-muted-foreground/60'
  } else if (primary?.danger) {
    primaryTextClass = 'text-destructive'
  }
  let detailPreview = <span className='text-muted-foreground/40'>—</span>
  if (primary) {
    detailPreview = (
      <span
        className={cn(
          'truncate leading-snug group-hover:underline',
          primaryTextClass
        )}
      >
        {primary.text}
        {hasMore && (
          <span className='text-muted-foreground/40 ml-0.5'>
            +{segments.length - 1}
          </span>
        )}
      </span>
    )
  } else if (log.content) {
    detailPreview = (
      <span className='text-muted-foreground truncate group-hover:underline'>
        {renderLogContent(other, t, log.content)}
      </span>
    )
  }

  return (
    <button
      type='button'
      className='group flex max-w-[200px] items-center gap-1 text-left text-xs'
      onClick={() => openDetailsLog(log)}
      title={t('Click to view full details')}
    >
      {detailPreview}
    </button>
  )
}
