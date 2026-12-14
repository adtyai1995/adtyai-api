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
import { Link } from '@tanstack/react-router'
import { Globe } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useAuthQuery } from '@/hooks/use-auth-query'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { api } from '@/lib/api'
import { formatUseTime } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { LOG_TYPE_ENUM } from '../../../constants'
import type { UsageLog } from '../../../data/schema'
import {
  getFirstResponseTimeColor,
  getResponseTimeColor,
  logTokenName,
} from '../../../lib/format'
import type { LogOtherData } from '../../../types'
import { DetailRow } from '../log-detail-layout'

function timingTextColorClass(
  variant: 'success' | 'warning' | 'danger'
): string {
  if (variant === 'success') return 'text-success'
  if (variant === 'warning') return 'text-warning'
  return 'text-destructive'
}

// Only the server can check archived billing evidence. Probe the open detail,
// never every row, and keep the trace ID readable even without a ticket link.
function RequestTicketLink(props: { requestId: string }) {
  const { t } = useTranslation()
  const check = useAuthQuery({
    queryKey: ['usage-log-ticket', props.requestId],
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{
        success: boolean
        data?: { audience: string }
      }>('/api/adty/tickets/request-audience', {
        params: { ref: props.requestId },
        signal,
      })
      const audience = requireServerSuccess(data).data?.audience
      return data.success && (audience === 'personal' || audience === 'team')
    },
  })
  if (!check.isSuccess || check.isFetching || !check.data) return null
  return (
    <Link
      to='/support'
      hash={`ticket:request:${encodeURIComponent(props.requestId)}`}
      className='text-sm underline'
    >
      {t('Submit ticket')}
    </Link>
  )
}

function TopupOrderLinks(props: {
  order: NonNullable<LogOtherData['topup_order']>
}) {
  const { t } = useTranslation()
  const tradeNo = props.order.trade_no
  const teamId = props.order.team_id
  const mine = useAuthQuery({
    queryKey: ['adty-team', 'mine'],
    enabled: teamId > 0,
    retry: false,
    meta: { errorToast: false },
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{
        success: boolean
        data?: { team?: { team_id: number; status: string } | null }
      }>('/api/adty/teams/mine', { signal })
      return requireServerSuccess(data).data?.team ?? null
    },
  })
  const teamOrder = teamId > 0
  if (
    teamOrder &&
    (!mine.isSuccess ||
      mine.isFetching ||
      mine.data?.team_id !== teamId ||
      mine.data.status !== 'active')
  ) {
    return null
  }
  return (
    <>
      <DetailRow
        label={t('Order number')}
        value={
          <Link
            to={teamOrder ? '/my-team' : '/wallet'}
            search={{ trade_no: tradeNo }}
            className='underline'
          >
            {tradeNo}
          </Link>
        }
        mono
      />
      <Link
        to='/support'
        hash={`ticket:${teamOrder ? 'team_order' : 'topup'}:${encodeURIComponent(tradeNo)}`}
        className='text-sm underline'
      >
        {t('Submit ticket')}
      </Link>
    </>
  )
}

export function LogOverviewSection(props: {
  log: UsageLog
  other: LogOtherData | null
  userId?: number
  isAdmin: boolean
  showAdminIp: boolean
  showTiming: boolean
  channelChain?: string
}) {
  const { t } = useTranslation()
  const { name: groupName } = useGroupDisplay()
  const { log, other, userId, isAdmin, showAdminIp, showTiming, channelChain } =
    props
  const requestLog =
    log.type === LOG_TYPE_ENUM.CONSUME ||
    log.type === LOG_TYPE_ENUM.ERROR ||
    log.type === LOG_TYPE_ENUM.REFUND
  const order = log.type === LOG_TYPE_ENUM.TOPUP ? other?.topup_order : null
  const rawGroup = (log.group || other?.group || '').trim()
  let displayGroup = ''
  if (rawGroup === 'auto') {
    displayGroup = t('Auto')
  } else if (rawGroup) {
    displayGroup = groupName(rawGroup)
  }

  return (
    <div className='min-w-0 space-y-1'>
      {log.request_id && (
        <DetailRow label={t('Request ID')} value={log.request_id} mono />
      )}
      {log.user_id === userId &&
        order &&
        typeof order.trade_no === 'string' &&
        order.trade_no.trim() &&
        Number.isSafeInteger(order.team_id) &&
        order.team_id >= 0 && <TopupOrderLinks order={order} />}
      {log.request_id && log.user_id === userId && requestLog && (
        <RequestTicketLink requestId={log.request_id} />
      )}
      {isAdmin && log.upstream_request_id && (
        <DetailRow
          label={t('Upstream Request ID')}
          value={log.upstream_request_id}
          mono
        />
      )}

      {isAdmin && log.channel > 0 && (
        <DetailRow
          label={t('Channel')}
          value={
            <span>
              {log.channel}
              {log.channel_name && (
                <span className='text-muted-foreground'>
                  {' '}
                  ({log.channel_name})
                </span>
              )}
            </span>
          }
          mono
        />
      )}

      {channelChain && isAdmin && (
        <DetailRow label={t('Retry Chain')} value={channelChain} mono />
      )}

      {log.token_name && (
        <DetailRow label={t('Token')} value={logTokenName(log, t)} mono />
      )}

      {displayGroup && (
        <DetailRow label={t('Group')} value={displayGroup} mono />
      )}

      {showAdminIp && (
        <DetailRow
          label={t('IP Address')}
          value={
            <span className='flex items-center gap-1'>
              <Globe className='text-warning size-3' aria-hidden='true' />
              {log.ip}
            </span>
          }
          mono
        />
      )}

      {showTiming && log.use_time > 0 && (
        <DetailRow
          label={t('Response Time')}
          value={
            <span
              className={cn(
                'font-medium',
                timingTextColorClass(
                  getResponseTimeColor(log.use_time, log.completion_tokens)
                )
              )}
            >
              {formatUseTime(log.use_time)}
              {log.is_stream && other?.frt != null && other.frt > 0 && (
                <span
                  className={cn(
                    'font-normal',
                    timingTextColorClass(
                      getFirstResponseTimeColor(other.frt / 1000)
                    )
                  )}
                >
                  {' '}
                  ({t('FRT')}: {formatUseTime(other.frt / 1000)})
                </span>
              )}
            </span>
          }
        />
      )}
    </div>
  )
}
