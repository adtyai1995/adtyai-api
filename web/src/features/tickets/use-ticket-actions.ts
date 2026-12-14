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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useGroupDisplay } from '@/hooks/use-group-display'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  createTicketRequest,
  deleteTicketImageRequest,
  exportAllTickets,
  findLastClosureEventId,
  isMissingTicketRecord,
  isTicketAccessDenied,
  postTicketImage,
  postTicketNoteRequest,
  postTicketReplyRequest,
  revokeTicketDetail,
  ticketDetailKey,
  updateTicketStatusRequest,
  type TicketListParams,
  type TicketRecipient,
} from './ticket-center-api'
import { ticketDraftLink, ticketOperationKey } from './ticket-draft'
import type { TicketPolicy } from './ticket-image-policy'
import {
  TICKET_UPLOAD_TOAST,
  useTicketSession,
  type Audience,
  type FailedUpload,
} from './ticket-session'
import {
  formatTicketNumber,
  readFileAsBase64,
  validateDetailImages,
  type TicketDetail,
  type TicketScope,
} from './ticket-types'
import type { TicketCreateDraft } from './use-ticket-create-draft'

export type TicketActionsInput = {
  userId?: number
  scope: TicketScope
  selected: number | null
  draftKey: string
  reply: string
  note: string
  listParams: TicketListParams
  detailData: TicketDetail | undefined
  imagePolicy: TicketPolicy | undefined
  effectiveImageMessage: number
  create: TicketCreateDraft
  setPending: (value: boolean) => void
  setPage: (value: number) => void
  setScope: (value: TicketScope) => void
  setCreateOpen: (value: boolean) => void
  selectTicket: (id: number | null) => void
  clearSubmittedDraft: (field: 'reply' | 'note', submitted: string) => void
}

export function useTicketActions(input: TicketActionsInput) {
  const { t } = useTranslation()
  const { name: groupName } = useGroupDisplay()
  const queryClient = useQueryClient()
  const attempts = useTicketSession((state) => state.attempts)
  const isCurrentSession = () =>
    useTicketSession.getState().epoch === input.create.epoch

  const [errors, setErrors] = useState<Record<string, string>>({})
  const createKey = `create:${input.create.key}`

  // The key is captured at submission, not when the response arrives.
  const setError = (value: string, key = input.draftKey) => {
    setErrors((previous) => ({ ...previous, [key]: value }))
  }
  const setCreateError = (value: string) => setError(value, createKey)

  const handleTicketFailure = (cause: unknown) => {
    if (!isCurrentSession()) return
    if (isTicketAccessDenied(cause)) {
      revokeTicketDetail(queryClient, input.userId, input.scope, input.selected)
      return
    }
    setError(getServerErrorMessage(cause, t('Failed to save')))
  }

  const idempotencyHeaders = (action: string, value: string) => ({
    'Idempotency-Key': ticketOperationKey(attempts, action, value),
  })

  const refresh = async (id = input.selected, scope = input.scope) => {
    if (!isCurrentSession()) return
    // TanStack reuses the first GET until it has data, even on invalidation.
    // Cancel only the affected detail, not a notification for another ticket.
    if (id !== null) {
      void queryClient.cancelQueries({
        queryKey: ticketDetailKey(input.userId, scope, id),
      })
    }
    await Promise.all([
      queryClient.invalidateQueries({
        queryKey: ['adty-tickets', input.userId],
        predicate: ({ queryKey }) =>
          queryKey[3] !== 'detail' ||
          (queryKey[2] === scope && queryKey[4] === id),
      }),
      invalidateSidebarBadges(queryClient),
    ])
  }

  const uploadInitialImages = async (batch: Omit<FailedUpload, 'reason'>) => {
    const failed: FailedUpload = { ...batch, files: [], reason: '' }
    for (const item of batch.files) {
      if (!isCurrentSession()) return
      try {
        await postTicketImage(
          {
            ticketId: batch.ticketId,
            messageId: batch.messageId,
            visibility: 'public',
            targetScope: batch.scope,
            encodedData: await readFileAsBase64(item.file),
            isCurrentSession,
            initial: true,
          },
          t
        )
      } catch (cause) {
        failed.files.push(item)
        failed.reason ||= getServerErrorMessage(
          cause,
          t('Only images are accepted')
        )
      }
    }
    if (!isCurrentSession()) return
    useTicketSession.setState((state) => {
      const uploads = state.uploads.filter(
        (entry) => entry.ticketId !== batch.ticketId
      )
      if (failed.files.length) uploads.push(failed)
      return { uploads }
    })
    if (failed.files.length && !input.create.isMounted()) {
      toast.error(
        t(
          'Ticket created. Return to Support Center to retry failed image uploads.'
        ),
        { id: TICKET_UPLOAD_TOAST }
      )
    }
  }

  const createTicket = async (targetScope: Audience) => {
    const create = input.create
    if (!isCurrentSession() || useTicketSession.getState().creating) return
    let recipient: TicketRecipient = { audience: 'personal' }
    if (targetScope === 'team') {
      if (!create.teamId) return
      recipient = { audience: 'team', expected_team_id: create.teamId }
    }
    const submittedUrl = window.location.href
    let createdId: number | null = null
    useTicketSession.setState({ creating: true })
    setCreateError('')
    try {
      const draft = {
        type: create.type,
        title: create.title.trim(),
        body: create.body.trim(),
        priority: create.priority,
        ...recipient,
        related_kind: create.related.trim() ? create.relatedKind : '',
        related_ref: create.relatedKind ? create.related.trim() : '',
      }
      const createdTicket = await createTicketRequest(
        draft,
        idempotencyHeaders(createKey, JSON.stringify(draft)),
        t
      )
      if (!isCurrentSession()) return
      createdId = createdTicket.id
      const pendingItems = create.createFiles
      attempts.delete(createKey)
      const stillEditing =
        create.isCurrent() && window.location.href === submittedUrl
      create.clearSubmitted()
      if (stillEditing) {
        if (ticketDraftLink(window.location.hash)) {
          window.history.replaceState(window.history.state, '', '#tickets')
        }
        input.setPage(1)
        input.setScope(targetScope)
        input.setCreateOpen(false)
        input.selectTicket(createdTicket.id)
      }

      if (pendingItems.length) {
        await uploadInitialImages({
          ticketId: createdTicket.id,
          ticketNumber: formatTicketNumber(createdTicket),
          scope: targetScope,
          teamId: create.teamId,
          messageId: createdTicket.initial_message_id ?? 0,
          files: pendingItems,
        })
      }
    } catch (cause) {
      setCreateError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      await refresh(createdId, targetScope)
      if (isCurrentSession()) useTicketSession.setState({ creating: false })
    }
  }

  const updateStatus = async (
    status: string,
    assigneeId?: number,
    nextPriority?: string
  ) => {
    if (input.selected === null) return
    input.setPending(true)
    setError('')
    try {
      const closure = findLastClosureEventId(input.detailData?.events)
      await updateTicketStatusRequest(
        {
          ticketId: input.selected,
          scope: input.scope,
          status,
          closureEventId: status === 'reopen' ? closure : undefined,
          assigneeId,
          priority: nextPriority,
          headers:
            status === 'reopen'
              ? idempotencyHeaders(`reopen:${input.selected}`, String(closure))
              : undefined,
        },
        t
      )
      await refresh()
    } catch (cause) {
      handleTicketFailure(cause)
    } finally {
      input.setPending(false)
    }
  }

  const submitReply = async () => {
    if (input.selected === null || input.reply.trim() === '') return
    input.setPending(true)
    setError('')
    try {
      await postTicketReplyRequest(
        {
          ticketId: input.selected,
          scope: input.scope,
          body: input.reply.trim(),
          headers: idempotencyHeaders(
            `${input.draftKey}:reply`,
            JSON.stringify([input.selected, input.scope, input.reply.trim()])
          ),
        },
        t
      )
      attempts.delete(`${input.draftKey}:reply`)
      input.clearSubmittedDraft('reply', input.reply)
      await refresh()
    } catch (cause) {
      handleTicketFailure(cause)
    } finally {
      input.setPending(false)
    }
  }

  const submitNote = async () => {
    if (input.selected === null || input.note.trim() === '') return
    input.setPending(true)
    setError('')
    try {
      await postTicketNoteRequest(
        {
          ticketId: input.selected,
          scope: input.scope,
          body: input.note.trim(),
          headers: idempotencyHeaders(
            `${input.draftKey}:note`,
            JSON.stringify([input.selected, input.scope, input.note.trim()])
          ),
        },
        t
      )
      attempts.delete(`${input.draftKey}:note`)
      input.clearSubmittedDraft('note', input.note)
      await refresh()
    } catch (cause) {
      handleTicketFailure(cause)
    } finally {
      input.setPending(false)
    }
  }

  const retryUpload = async (batch: FailedUpload) => {
    if (
      !input.detailData ||
      input.selected !== batch.ticketId ||
      input.scope !== batch.scope
    ) {
      return
    }
    if (!isCurrentSession() || useTicketSession.getState().creating) return
    useTicketSession.setState({ creating: true })
    setError('')
    try {
      await uploadInitialImages(batch)
    } finally {
      await refresh()
      if (isCurrentSession()) useTicketSession.setState({ creating: false })
    }
  }

  const uploadImages = async (files: File[]) => {
    if (input.selected === null || !input.detailData || !files.length) return
    const validationError = validateDetailImages(
      files,
      input.detailData,
      input.imagePolicy,
      t
    )
    if (validationError) {
      setError(validationError)
      return
    }
    input.setPending(true)
    setError('')
    try {
      const targetMessageId = input.effectiveImageMessage
      const visibility =
        input.detailData?.messages.find(
          (message) => message.id === targetMessageId
        )?.visibility ?? 'public'
      let failedCount = 0
      let firstErr = ''
      for (const file of files) {
        if (!isCurrentSession()) return
        try {
          const encoded = await readFileAsBase64(file)
          await postTicketImage(
            {
              ticketId: input.selected,
              messageId: targetMessageId,
              visibility,
              targetScope: input.scope,
              encodedData: encoded,
              isCurrentSession,
            },
            t
          )
        } catch (cause) {
          if (isTicketAccessDenied(cause)) throw cause
          failedCount += 1
          if (!firstErr) {
            firstErr = getServerErrorMessage(
              cause,
              t('Only images are accepted')
            )
          }
        }
      }
      if (failedCount > 0) {
        setError(
          failedCount === 1 && files.length === 1
            ? firstErr
            : t('{{failed}} of {{total}} images failed to upload: {{reason}}', {
                failed: failedCount,
                total: files.length,
                reason: firstErr,
              })
        )
      }
    } catch (cause) {
      handleTicketFailure(cause)
    } finally {
      await refresh()
      input.setPending(false)
    }
  }

  const deleteImage = async (imageId: number) => {
    if (input.selected === null) return
    input.setPending(true)
    setError('')
    try {
      await deleteTicketImageRequest(input.selected, imageId, input.scope, t)
      await refresh()
    } catch (cause) {
      // A missing attachment says nothing about access to its parent ticket.
      if (isMissingTicketRecord(cause)) await refresh()
      else handleTicketFailure(cause)
    } finally {
      input.setPending(false)
    }
  }

  const exportTickets = async () => {
    input.setPending(true)
    setError('')
    try {
      await exportAllTickets(input.listParams, t, groupName)
    } catch (cause) {
      setError(getServerErrorMessage(cause, t('Failed to load data')))
    } finally {
      input.setPending(false)
    }
  }

  return {
    error: errors[input.draftKey] ?? '',
    createError: errors[createKey] ?? '',
    setCreateError,
    refresh,
    createTicket,
    updateStatus,
    submitReply,
    submitNote,
    uploadImages,
    retryUpload,
    deleteImage,
    exportTickets,
  }
}
