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
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { createServerError } from '@/lib/server-error-message'

import {
  personal,
  useTicketSession,
  type Audience,
  type DraftFields,
} from './ticket-session'

const emptyFields: DraftFields = {
  title: '',
  body: '',
  priority: 'normal',
  createFiles: [],
}

function setContext(context: typeof personal) {
  useTicketSession.setState({ context })
}

function createDraftKey(
  userId: number | undefined,
  complaint: boolean,
  audience: Audience | undefined,
  teamId?: number,
  relatedKind = '',
  relatedRef = ''
) {
  return JSON.stringify([
    userId,
    complaint,
    audience,
    teamId,
    relatedKind,
    relatedRef,
  ])
}

export function useTicketCreateDraft(input: {
  userId?: number
  teamId?: number
  open: boolean
}) {
  const { t } = useTranslation()
  const saved = useTicketSession((state) => state.context)
  const drafts = useTicketSession((state) => state.drafts)
  const epoch = useTicketSession((state) => state.epoch)
  const context: typeof personal =
    saved.teamId && saved.teamId !== input.teamId
      ? { ...personal, audience: 'team' }
      : saved
  const [complaint, setComplaint] = useState(false)
  const selection = complaint ? personal : context
  const { relatedKind, related } = selection
  const relatedRef = related.trim()
  const refTooLong = new TextEncoder().encode(relatedRef).length > 64
  const isRequest = relatedKind === 'request'
  const requestRef = isRequest ? relatedRef : ''
  const request = useAuthQuery({
    queryKey: [
      'ticket-request-audience',
      input.userId,
      requestRef,
      input.teamId,
      epoch,
    ],
    gcTime: 0,
    enabled: input.open && !refTooLong && Boolean(requestRef && input.userId),
    retry: false,
    queryFn: async ({ signal }) => {
      const { data } = await api.get('/api/adty/tickets/request-audience', {
        params: { ref: requestRef },
        signal,
      })
      if (
        !data.success ||
        !['personal', 'team'].includes(data.data?.audience)
      ) {
        throw createServerError(data, t('Failed to load data'))
      }
      return data.data.audience as Audience
    },
  })

  // Use the payer of this exact request, never the previous reference's result.
  const audience = isRequest ? request.data : selection.audience
  const accountConflict = selection.type === 'account' && audience === 'team'
  const teamId = audience === 'team' ? input.teamId : undefined
  // A team link can arrive before the list, or resolve via a payer lookup.
  // Bind the reference as well as its fields once membership is known.
  useLayoutEffect(() => {
    if (teamId && !saved.teamId && !complaint) setContext({ ...saved, teamId })
  }, [teamId, saved, complaint])
  const key = createDraftKey(
    input.userId,
    complaint,
    audience,
    teamId,
    relatedKind,
    relatedRef
  )
  const fields = accountConflict ? emptyFields : (drafts[key] ?? emptyFields)
  const type = complaint ? 'complaint' : (fields.type ?? selection.type)
  const current = useRef<{
    key: string
    fields: DraftFields
    open: boolean
  } | null>(null)
  useLayoutEffect(() => {
    current.current = { key, fields, open: input.open }
    return () => {
      current.current = null
    }
  }, [key, fields, input.open])

  const openLink = useCallback(
    (source: { kind: string; ref: string } | null) => {
      setComplaint(false)
      if (!source) {
        setContext(personal)
        return
      }
      setContext({
        type:
          source.kind === 'request' || source.kind === 'team_key'
            ? 'api'
            : 'billing',
        audience: source.kind.startsWith('team_') ? 'team' : 'personal',
        relatedKind: source.kind,
        related: source.ref,
      })
    },
    []
  )

  function update(patch: Partial<DraftFields>, target = key) {
    useTicketSession.setState(({ drafts }) => ({
      drafts: {
        ...drafts,
        [target]: { ...emptyFields, type, ...drafts[target], ...patch },
      },
    }))
  }

  function changeType(nextType: string) {
    if (nextType === 'account' && audience === 'team') {
      setContext({ ...personal, type: nextType })
      update(
        { type: nextType },
        createDraftKey(input.userId, false, 'personal')
      )
    } else {
      setContext({ ...context, type: nextType })
      if (audience) update({ type: nextType })
    }
  }

  function changeKind(kind: string) {
    setContext({
      type,
      relatedKind: kind,
      related: '',
      audience: kind.startsWith('team_') ? 'team' : 'personal',
    })
  }

  function sameDraft() {
    const active = current.current
    return active?.key === key && active.fields === fields
  }

  // A late response may only consume the submitted snapshot. A different
  // active link stays open, and edits made after submission stay intact.
  function clearSubmitted() {
    useTicketSession.setState((state) => {
      if (state.drafts[key] !== fields) return state
      const drafts = { ...state.drafts }
      delete drafts[key]
      const reset = !complaint && (sameDraft() || state.context === context)
      return { drafts, context: reset ? personal : state.context }
    })
  }

  return {
    ...fields,
    epoch,
    key,
    teamId,
    complaint,
    type,
    audience,
    relatedKind,
    related,
    refTooLong,
    accountConflict,
    requestPending: isRequest && request.isFetching,
    requestFailed: isRequest && request.isError,
    openLink,
    setComplaint,
    update,
    changeType,
    changeKind,
    changeRelated: (value: string) =>
      setContext({ ...context, type, related: value, teamId: undefined }),
    changeAudience: (value: string) =>
      setContext({
        ...context,
        type,
        audience: value === 'team' ? 'team' : 'personal',
        teamId: undefined,
      }),
    isMounted: () => current.current !== null,
    isCurrent: () => current.current?.open === true && sameDraft(),
    clearSubmitted,
  }
}

export type TicketCreateDraft = ReturnType<typeof useTicketCreateDraft>
