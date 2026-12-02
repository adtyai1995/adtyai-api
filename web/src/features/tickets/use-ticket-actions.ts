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
import { useRef, type RefObject } from 'react'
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
  postTicketImage,
  postTicketNoteRequest,
  postTicketReplyRequest,
  updateTicketStatusRequest,
  type TicketListParams,
} from './ticket-center-api'
import type { PendingCreateFile } from './ticket-create-dialog'
import { ticketDraftLink, ticketOperationKey } from './ticket-draft'
import type { TicketPolicy } from './ticket-image-policy'
import {
  readFileAsBase64,
  validateTicketImageBatch,
  type TicketDetail,
  type TicketScope,
} from './ticket-types'

export type TicketActionsInput = {
  scope: TicketScope
  selected: number | null
  draftKey: string
  reply: string
  note: string
  listParams: TicketListParams
  detailData: TicketDetail | undefined
  imagePolicy: TicketPolicy | undefined
  effectiveImageMessage: number
  createVersion: RefObject<number>
  title: string
  body: string
  type: string
  priority: string
  relatedKind: string
  related: string
  createFiles: PendingCreateFile[]
  setPending: (value: boolean) => void
  setError: (value: string) => void
  setPage: (value: number) => void
  setScope: (value: TicketScope) => void
  setCreateOpen: (value: boolean) => void
  setCreateFiles: (value: PendingCreateFile[]) => void
  selectTicket: (id: number | null) => void
  resetCreateFields: () => void
  clearSubmittedDraft: (field: 'reply' | 'note', submitted: string) => void
}

export function useTicketActions(input: TicketActionsInput) {
  const { t } = useTranslation()
  const { name: groupName } = useGroupDisplay()
  const queryClient = useQueryClient()
  const attempts = useRef(new Map<string, { key: string; value: string }>())

  const idempotencyHeaders = (action: string, value: string) => ({
    'Idempotency-Key': ticketOperationKey(attempts.current, action, value),
  })

  const refresh = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['adty-tickets'] }),
      invalidateSidebarBadges(queryClient),
    ])
  }

  const createTicket = async (resolvedAudience: string) => {
    const submittedVersion = input.createVersion.current
    input.setPending(true)
    input.setError('')
    try {
      const draft = {
        type: input.type,
        title: input.title.trim(),
        body: input.body.trim(),
        priority: input.priority,
        audience: resolvedAudience,
        related_kind: input.related.trim() ? input.relatedKind : '',
        related_ref: input.relatedKind ? input.related.trim() : '',
      }
      const createdTicket = await createTicketRequest(
        draft,
        idempotencyHeaders('create', JSON.stringify(draft)),
        t
      )
      const targetScope: TicketScope =
        resolvedAudience === 'team' ? 'team' : 'personal'
      const pendingItems = [...input.createFiles]
      attempts.current.delete('create')
      if (submittedVersion === input.createVersion.current) {
        input.resetCreateFields()
        if (ticketDraftLink(window.location.hash)) {
          window.history.replaceState(window.history.state, '', '#tickets')
        }
      }
      input.setPage(1)
      input.setScope(targetScope)
      input.setCreateOpen(false)
      input.setCreateFiles([])
      input.selectTicket(createdTicket.id)

      const firstMessageId = createdTicket.initial_message_id ?? 0
      const failedItems: PendingCreateFile[] = []
      let firstErr = ''
      for (const item of pendingItems) {
        try {
          const encoded = await readFileAsBase64(item.file)
          await postTicketImage(
            {
              ticketId: createdTicket.id,
              messageId: firstMessageId,
              visibility: 'public',
              targetScope,
              encodedData: encoded,
              initial: true,
            },
            t
          )
        } catch (cause) {
          failedItems.push(item)
          if (!firstErr) {
            firstErr = getServerErrorMessage(
              cause,
              t('Only images are accepted')
            )
          }
        }
      }
      if (failedItems.length > 0) {
        const failedNames = failedItems.map((item) => item.file.name).join(', ')
        const failureMessage = t(
          'Ticket created, but some images failed to upload ({{files}}): {{reason}}. Please re-upload them in the ticket details.',
          {
            files: failedNames,
            reason: firstErr,
          }
        )
        input.setError(failureMessage)
        toast.error(failureMessage)
      }
    } catch (cause) {
      input.setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      await refresh()
      input.setPending(false)
    }
  }

  const updateStatus = async (
    status: string,
    assigneeId?: number,
    nextPriority?: string
  ) => {
    if (input.selected === null) return
    input.setPending(true)
    input.setError('')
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
      input.setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      input.setPending(false)
    }
  }

  const submitReply = async () => {
    if (input.selected === null || input.reply.trim() === '') return
    input.setPending(true)
    input.setError('')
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
      attempts.current.delete(`${input.draftKey}:reply`)
      input.clearSubmittedDraft('reply', input.reply)
      await refresh()
    } catch (cause) {
      input.setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      input.setPending(false)
    }
  }

  const submitNote = async () => {
    if (input.selected === null || input.note.trim() === '') return
    input.setPending(true)
    input.setError('')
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
      attempts.current.delete(`${input.draftKey}:note`)
      input.clearSubmittedDraft('note', input.note)
      await refresh()
    } catch (cause) {
      input.setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      input.setPending(false)
    }
  }

  const uploadImages = async (files: File[]) => {
    if (input.selected === null || files.length === 0) return
    const existingImages = input.detailData?.images ?? []
    const existingTotal = existingImages.reduce(
      (sum, image) => sum + (image.size ?? 0),
      0
    )
    const validationError = validateTicketImageBatch(
      files,
      existingImages.length,
      existingTotal,
      input.imagePolicy,
      t
    )
    if (validationError) {
      input.setError(validationError)
      return
    }
    input.setPending(true)
    input.setError('')
    try {
      const targetMessageId = input.effectiveImageMessage
      const visibility =
        input.detailData?.messages.find(
          (message) => message.id === targetMessageId
        )?.visibility ?? 'public'
      let failedCount = 0
      let firstErr = ''
      for (const file of files) {
        try {
          const encoded = await readFileAsBase64(file)
          await postTicketImage(
            {
              ticketId: input.selected,
              messageId: targetMessageId,
              visibility,
              targetScope: input.scope,
              encodedData: encoded,
            },
            t
          )
        } catch (cause) {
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
        input.setError(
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
      input.setError(
        getServerErrorMessage(cause, t('Only images are accepted'))
      )
    } finally {
      await refresh()
      input.setPending(false)
    }
  }

  const deleteImage = async (imageId: number) => {
    if (input.selected === null) return
    input.setPending(true)
    input.setError('')
    try {
      await deleteTicketImageRequest(input.selected, imageId, input.scope, t)
      await refresh()
    } catch (cause) {
      input.setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      input.setPending(false)
    }
  }

  const exportTickets = async () => {
    input.setPending(true)
    input.setError('')
    try {
      await exportAllTickets(input.listParams, t, groupName)
    } catch (cause) {
      input.setError(getServerErrorMessage(cause, t('Failed to load data')))
    } finally {
      input.setPending(false)
    }
  }

  return {
    refresh,
    createTicket,
    updateStatus,
    submitReply,
    submitNote,
    uploadImages,
    deleteImage,
    exportTickets,
  }
}
