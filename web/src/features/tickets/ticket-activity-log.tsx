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
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { formatUserIdentity } from '@/lib/format-user-identity'

import { ticketRelations } from './ticket-draft'
import {
  normalizeTicketStatus,
  TICKET_STATUS_LABELS,
  ticketStatusLabel,
} from './ticket-status'
import {
  formatTicketShortTime,
  TICKET_EVENT_LABELS,
  TICKET_PRIORITIES,
  type TicketDetail,
} from './ticket-types'

function collectKnownUsernames(detail: TicketDetail): Map<number, string> {
  const map = new Map<number, string>()
  if (detail.ticket.user_id > 0 && detail.ticket.username) {
    map.set(detail.ticket.user_id, detail.ticket.username)
  }
  if (detail.ticket.assignee_id && detail.ticket.assignee_username) {
    map.set(detail.ticket.assignee_id, detail.ticket.assignee_username)
  }
  for (const handler of detail.assignees ?? []) {
    if (handler.id > 0 && handler.username) {
      map.set(handler.id, handler.username)
    }
  }
  for (const msg of detail.messages) {
    if (msg.author_id > 0 && msg.author_username) {
      map.set(msg.author_id, msg.author_username)
    }
  }
  for (const ev of detail.events ?? []) {
    if (ev.actor_id && ev.actor_username) {
      map.set(ev.actor_id, ev.actor_username)
    }
    if (ev.from_assignee_id && ev.from_assignee_username) {
      map.set(ev.from_assignee_id, ev.from_assignee_username)
    }
    if (ev.to_assignee_id && ev.to_assignee_username) {
      map.set(ev.to_assignee_id, ev.to_assignee_username)
    }
  }
  return map
}

export function TicketActivityLog(props: { detail: TicketDetail }) {
  const { t } = useTranslation()
  const [eventsExpanded, setEventsExpanded] = useState(false)
  const { detail } = props

  const visibleEvents = (detail.events ?? []).filter(
    (event) => event.action !== 'note' || detail.can_note
  )
  if (visibleEvents.length === 0) return null

  const knownUsernames = collectKnownUsernames(detail)
  const formatEventAssignee = (
    assigneeId: number,
    assigneeUsername?: string
  ): string => {
    if (assigneeId <= 0) return t('Unassigned')
    const resolvedName =
      assigneeUsername?.trim() || knownUsernames.get(assigneeId)
    return formatUserIdentity(assigneeId, resolvedName)
  }

  return (
    <div className='border-border rounded-xl border'>
      <button
        type='button'
        className='hover:bg-muted/40 flex w-full items-center justify-between px-4 py-2.5 text-left text-xs font-medium transition-colors'
        aria-expanded={eventsExpanded}
        onClick={() => setEventsExpanded((prev) => !prev)}
      >
        <span>
          {t('Activity history')} ({visibleEvents.length})
        </span>
        <ChevronDown
          className={
            eventsExpanded
              ? 'size-4 rotate-180 transition-transform'
              : 'size-4 transition-transform'
          }
          aria-hidden='true'
        />
      </button>
      {eventsExpanded && (
        <div className='border-border divide-border divide-y border-t px-4 py-2'>
          {visibleEvents.map((event) => {
            let actorLabel = ''
            if (
              detail.can_manage &&
              ((event.actor_id ?? 0) > 0 || event.actor_username)
            ) {
              const fallbackActorName = event.actor_id
                ? knownUsernames.get(event.actor_id)
                : undefined
              actorLabel = formatUserIdentity(
                event.actor_id,
                event.actor_username?.trim() || fallbackActorName
              )
            }
            let detailLabel = ''
            const isAssignmentEvent =
              event.action === 'assign' || event.action === 'transfer'
            if (isAssignmentEvent && detail.can_manage) {
              if (
                event.from_assignee_id !== undefined ||
                event.to_assignee_id !== undefined
              ) {
                detailLabel = `${formatEventAssignee(
                  event.from_assignee_id ?? 0,
                  event.from_assignee_username
                )} → ${formatEventAssignee(
                  event.to_assignee_id ?? 0,
                  event.to_assignee_username
                )}`
              } else if (event.detail) {
                const arrowMatch = /^\s*(\d+)\s*(?:→|->)\s*(\d+)\s*$/.exec(
                  event.detail
                )
                const singleIdMatch = /^\s*(\d+)\s*$/.exec(event.detail)
                if (arrowMatch) {
                  detailLabel = `${formatEventAssignee(
                    Number(arrowMatch[1]),
                    event.from_assignee_username
                  )} → ${formatEventAssignee(
                    Number(arrowMatch[2]),
                    event.to_assignee_username
                  )}`
                } else if (singleIdMatch) {
                  detailLabel = formatEventAssignee(
                    Number(singleIdMatch[1]),
                    event.to_assignee_username
                  )
                } else {
                  detailLabel = event.detail
                }
              }
            } else if (event.action === 'create') {
              if (
                event.detail &&
                Object.hasOwn(ticketRelations, event.detail)
              ) {
                detailLabel = t(ticketRelations[event.detail])
              }
            } else if (event.detail) {
              detailLabel = event.detail
              if (TICKET_STATUS_LABELS[normalizeTicketStatus(event.detail)]) {
                detailLabel = t(ticketStatusLabel(event.detail))
              } else if (event.action === 'priority') {
                detailLabel = t(TICKET_PRIORITIES[event.detail] ?? event.detail)
              }
            }
            return (
              <div
                key={event.id}
                className='text-muted-foreground flex flex-wrap items-center justify-between gap-2 py-1.5 text-xs'
              >
                <span>
                  {t(TICKET_EVENT_LABELS[event.action] ?? event.action)}
                  {actorLabel ? ` · ${actorLabel}` : ''}
                  {detailLabel ? ` · ${detailLabel}` : ''}
                </span>
                {event.created_at ? (
                  <span className='tabular-nums'>
                    {formatTicketShortTime(event.created_at)}
                  </span>
                ) : null}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
