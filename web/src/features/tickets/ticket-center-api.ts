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
import type { QueryClient, QueryFunctionContext } from '@tanstack/react-query'
import type { TFunction } from 'i18next'

import { api } from '@/lib/api'
import {
  createServerError,
  getServerErrorSources,
  getServerErrorStatus,
} from '@/lib/server-error-message'

import { hashTicketImageData } from './ticket-hash'
import type { TicketPolicy } from './ticket-image-policy'
import type { TicketBadges } from './ticket-status'
import type {
  Ticket,
  TicketDetail,
  TicketEvent,
  TicketList,
  TicketMessage,
  TicketScope,
} from './ticket-types'

export const TICKET_PAGE_SIZE = 20

export type TicketListParams = {
  scope: TicketScope
  q: string | undefined
  status: string | undefined
  priority: string | undefined
  type: string | undefined
  assignee_id: string | undefined
  date_from: string | undefined
  date_to: string | undefined
  p: number
  page: number
  page_size: number
}

export type TicketListResult = {
  tickets: Ticket[]
  total: number
  imagePolicy: TicketPolicy | undefined
  canViewTeam: boolean
  teamId?: number
  can_note: boolean
  can_manage: boolean
  badges: TicketBadges | undefined
}

export type TicketRecipient =
  | { audience: 'team'; expected_team_id: number }
  | { audience: 'personal'; expected_team_id?: never }

export type TicketCreatePayload = TicketRecipient & {
  type: string
  title: string
  body: string
  priority: string
  related_kind: string
  related_ref: string
}

export function ticketDetailKey(
  userId: number | undefined,
  scope: TicketScope,
  id: number | null
) {
  return ['adty-tickets', userId, scope, 'detail', id] as const
}

export function revokeTicketDetail(
  client: QueryClient,
  userId: number | undefined,
  scope: TicketScope,
  id: number | null
) {
  const filter = { queryKey: ticketDetailKey(userId, scope, id) }
  void client.cancelQueries(filter)
  client.setQueriesData(filter, null)
}

export function isMissingTicketRecord(error: unknown): boolean {
  const status = getServerErrorStatus(error)
  if (status === 401 || status === 403) return false
  return getServerErrorSources(error).some(
    (source) => (source.message_key || source.message) === 'record not found'
  )
}

export function isTicketAccessDenied(error: unknown): boolean {
  const status = getServerErrorStatus(error)
  if (status === 401 || status === 403 || status === 404) return true
  // Workspace denials and a scoped lookup that no longer finds the ticket
  // both use HTTP 200. Read the original payload, not a translated Error.
  return getServerErrorSources(error).some((source) => {
    const reason = source.message_key || source.message
    return (
      reason === 'No permission to perform this action' ||
      reason === 'record not found' ||
      reason === 'You are not in a team' ||
      source.code === 'SECURITY_ACTION_FORBIDDEN'
    )
  })
}

export async function readTicketQuery<T>(
  context: QueryFunctionContext,
  request: Promise<T>
): Promise<T | null> {
  try {
    return await request
  } catch (error) {
    // React Query retains data on refetch errors. Forget revoked content so
    // a later offline retry cannot bring it back, but keep the failed status.
    if (!context.signal.aborted && isTicketAccessDenied(error)) {
      context.client.setQueryData(context.queryKey, null)
    }
    throw error
  }
}

export async function fetchTicketList(
  params: TicketListParams,
  t: TFunction,
  signal: AbortSignal
): Promise<TicketListResult> {
  const response = await api.get('/api/adty/tickets', { params, signal })
  const payload = response.data as {
    success?: boolean
    data?: TicketList
    message?: string
  }
  if (!payload.success) {
    throw createServerError(payload, t('Failed to load data'))
  }
  const teamId = payload.data?.team_id
  const canViewTeam = payload.data?.can_view_team === true
  return {
    tickets: payload.data?.tickets ?? [],
    total: payload.data?.total ?? 0,
    imagePolicy: payload.data?.image_policy,
    canViewTeam,
    teamId:
      canViewTeam && teamId && Number.isSafeInteger(teamId) && teamId > 0
        ? teamId
        : undefined,
    can_note: Boolean(payload.data?.can_note),
    can_manage: Boolean(payload.data?.can_manage),
    badges: payload.data?.badges,
  }
}

export async function fetchTicketDetail(
  ticketId: number,
  scope: TicketScope,
  t: TFunction,
  signal: AbortSignal
): Promise<TicketDetail> {
  const response = await api.get(`/api/adty/tickets/${ticketId}`, {
    params: { scope },
    signal,
  })
  const payload = response.data as {
    success?: boolean
    data?: TicketDetail
    message?: string
  }
  if (!payload.success || !payload.data) {
    throw createServerError(payload, t('Failed to load data'))
  }
  return payload.data
}

export async function createTicketRequest(
  draft: TicketCreatePayload,
  headers: Record<string, string>,
  t: TFunction
): Promise<Ticket> {
  const response = await api.post('/api/adty/tickets', draft, { headers })
  const payload = response.data as {
    success?: boolean
    message?: string
    data?: Ticket
  }
  if (!payload.success || !payload.data) {
    throw createServerError(payload, t('Failed to save'))
  }
  return payload.data
}

export async function postTicketImage(
  input: {
    ticketId: number
    messageId: number
    visibility: string | undefined
    targetScope: string
    encodedData: string
    isCurrentSession: () => boolean
    initial?: boolean
  },
  t: TFunction
): Promise<void> {
  const hash = await hashTicketImageData(input.encodedData)
  // File reading and hashing can outlive the account that selected the image.
  // Check again before the HTTP client attaches the current login.
  if (!input.isCurrentSession()) return
  const response = await api.post(
    `/api/adty/tickets/${input.ticketId}/images`,
    {
      data: input.encodedData,
      message_id: input.messageId,
      visibility: input.visibility || 'public',
      ...(input.initial ? { initial: true } : {}),
    },
    {
      params: {
        scope: input.targetScope,
        ...(input.initial ? { initial: '1' } : {}),
      },
      headers: { 'Idempotency-Key': `image:${input.messageId}:${hash}` },
    }
  )
  const payload = response.data as { success?: boolean; message?: string }
  if (!payload?.success) {
    throw createServerError(payload, t('Only images are accepted'))
  }
}

export async function updateTicketStatusRequest(
  input: {
    ticketId: number
    scope: TicketScope
    status: string
    closureEventId?: number
    assigneeId?: number
    priority?: string
    headers?: Record<string, string>
  },
  t: TFunction
): Promise<void> {
  const response = await api.post(
    `/api/adty/tickets/${input.ticketId}/status`,
    {
      status: input.status,
      closure_event_id: input.closureEventId,
      assignee_id: input.assigneeId ?? 0,
      priority: input.priority,
    },
    {
      params: { scope: input.scope },
      headers: input.headers,
    }
  )
  const payload = response.data as { success?: boolean; message?: string }
  if (!payload.success) {
    throw createServerError(payload, t('Failed to save'))
  }
}

export async function postTicketReplyRequest(
  input: {
    ticketId: number
    scope: TicketScope
    body: string
    headers: Record<string, string>
  },
  t: TFunction
): Promise<void> {
  const response = await api.post(
    `/api/adty/tickets/${input.ticketId}/replies`,
    { body: input.body },
    {
      params: { scope: input.scope },
      headers: input.headers,
    }
  )
  const payload = response.data as { success?: boolean; message?: string }
  if (!payload?.success) {
    throw createServerError(payload, t('Failed to save'))
  }
}

export async function postTicketNoteRequest(
  input: {
    ticketId: number
    scope: TicketScope
    body: string
    headers: Record<string, string>
  },
  t: TFunction
): Promise<void> {
  const response = await api.post(
    `/api/adty/tickets/${input.ticketId}/notes`,
    { body: input.body },
    {
      params: { scope: input.scope },
      headers: input.headers,
    }
  )
  const payload = response.data as { success?: boolean; message?: string }
  if (!payload?.success) {
    throw createServerError(payload, t('Failed to save'))
  }
}

export async function deleteTicketImageRequest(
  ticketId: number,
  imageId: number,
  scope: TicketScope,
  t: TFunction
): Promise<void> {
  const response = await api.delete(
    `/api/adty/tickets/${ticketId}/images/${imageId}`,
    { params: { scope } }
  )
  const payload = response.data as { success?: boolean; message?: string }
  if (!payload?.success) {
    throw createServerError(payload, t('Failed to save'))
  }
}

export async function exportAllTickets(
  listParams: TicketListParams,
  t: TFunction,
  resolveGroupName?: (group: string) => string
): Promise<void> {
  const rows: Ticket[] = []
  let before = 0
  const shouldMapGroup =
    Boolean(resolveGroupName) && listParams.scope !== 'platform'
  for (;;) {
    const response = await api.get('/api/adty/tickets', {
      params: {
        ...listParams,
        p: 1,
        page: 1,
        page_size: 100,
        before_id: before,
      },
    })
    if (!response.data.success) {
      throw createServerError(response.data, t('Failed to load data'))
    }
    const batch = (response.data.data as TicketList).tickets ?? []
    for (const item of batch) {
      if (shouldMapGroup && item.related_group && resolveGroupName) {
        const rawGroup = item.related_group.trim()
        rows.push({
          ...item,
          related_group:
            rawGroup === 'auto' ? t('Auto') : resolveGroupName(rawGroup),
        })
      } else {
        rows.push(item)
      }
    }
    const last = batch.at(-1)
    if (batch.length < 100 || !last) break
    before = last.id
  }
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(rows, null, 2)], { type: 'application/json' })
  )
  const link = document.createElement('a')
  link.href = url
  link.download = 'tickets.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function findLastClosureEventId(
  events: TicketEvent[] | undefined
): number {
  const list = events ?? []
  for (let index = list.length - 1; index >= 0; index -= 1) {
    const event = list[index]
    if (
      event.action === 'status' &&
      ['closed', 'resolved'].includes(event.detail ?? '')
    ) {
      return event.id
    }
  }
  return 0
}

export function resolveEffectiveImageMessage(
  messages: TicketMessage[] | undefined,
  userId: number | undefined,
  selectedMessageId: number | null
): number {
  const authorMessages = (messages ?? []).filter(
    (message) => message.author_id === userId
  )
  const latestAuthorMessageId = authorMessages.at(-1)?.id ?? 0
  if (selectedMessageId === null) {
    return latestAuthorMessageId
  }
  if (
    selectedMessageId === 0 ||
    authorMessages.some((message) => message.id === selectedMessageId)
  ) {
    return selectedMessageId
  }
  return latestAuthorMessageId
}
