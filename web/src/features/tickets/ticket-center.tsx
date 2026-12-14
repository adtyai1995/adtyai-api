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
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  fetchTicketDetail,
  fetchTicketList,
  readTicketQuery,
  resolveEffectiveImageMessage,
  revokeTicketDetail,
  TICKET_PAGE_SIZE,
  ticketDetailKey,
  type TicketListResult,
} from './ticket-center-api'
import { TicketCreateDialog } from './ticket-create-dialog'
import { TicketDetailView } from './ticket-detail-view'
import { ticketDraftLink } from './ticket-draft'
import { TicketImagePolicySettings } from './ticket-image-policy'
import { TicketListPanel } from './ticket-list-panel'
import { TicketListToolbar } from './ticket-list-toolbar'
import { useTicketSession } from './ticket-session'
import type { TicketDetail, TicketScope } from './ticket-types'
import { TicketUploadFailures } from './ticket-upload-failures'
import { useTicketActions } from './use-ticket-actions'
import { useTicketCreateDraft } from './use-ticket-create-draft'
import { useTicketFilters } from './use-ticket-filters'

export function TicketCenter(props: {
  scope?: TicketScope
  allowComplaint?: boolean
}) {
  const epoch = useTicketSession((state) => state.epoch)
  const workspace = props.scope ?? 'personal'
  const userId = useAuthStore((state) => state.auth.user?.id)
  if (!userId) return null
  return (
    <TicketWorkspace
      key={`${epoch}-${workspace}`}
      epoch={epoch}
      workspace={workspace}
      userId={userId}
      allowComplaint={props.allowComplaint}
    />
  )
}

function TicketWorkspace(props: {
  workspace: TicketScope
  epoch: number
  userId?: number
  allowComplaint?: boolean
}) {
  const workspace = props.workspace
  const queryClient = useQueryClient()
  const userId = props.userId
  const { t } = useTranslation()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const isAdminView = workspace !== 'personal'

  const [scope, setScope] = useState<TicketScope>(workspace)
  const [page, setPage] = useState(1)
  const [accessCheck, setAccessCheck] = useState(0)
  const [selected, setSelected] = useState<number | null>(null)
  const [createOpen, setCreateOpen] = useState(false)
  const [policyOpen, setPolicyOpen] = useState(false)

  // Detail state
  const [imageMessage, setImageMessage] = useState<number | null>(null)
  const [assignee, setAssignee] = useState('')
  const [saving, setPending] = useState(false)
  const creating = useTicketSession((state) => state.creating)
  const pending = saving || (!isAdminView && creating)

  const resetPage = useCallback(() => setPage(1), [])
  const filters = useTicketFilters({
    workspace,
    scope,
    page,
    isAdminView,
    onResetPage: resetPage,
  })

  const selectTicket = useCallback((id: number | null) => {
    setSelected(id)
    setAssignee('')
    setImageMessage(null)
  }, [])

  const list = useAuthQuery<TicketListResult | null>({
    queryKey: [
      'adty-tickets',
      userId,
      scope,
      'list',
      filters.listParams,
      props.epoch,
    ],
    gcTime: 0,
    retry: false,
    refetchInterval: (q) => (q.state.data === null ? false : 30_000),
    placeholderData: (data, previous) =>
      previous?.queryKey[2] === scope ? data : undefined,
    queryFn: (context) =>
      readTicketQuery(
        context,
        fetchTicketList(filters.listParams, t, context.signal)
      ),
  })
  const scopeDenied =
    list.data === null || (scope === 'team' && list.data?.canViewTeam === false)

  const create = useTicketCreateDraft({
    userId,
    teamId: list.data?.teamId,
    open: createOpen,
  })
  const openLink = create.openLink

  function showPersonalTickets() {
    setScope('personal')
    setPage(1)
    selectTicket(null)
    if (/^#case-\d+-team$/.test(window.location.hash)) {
      window.history.replaceState(window.history.state, '', '#tickets')
    }
  }

  useEffect(() => {
    function readLink() {
      const hash = window.location.hash
      const match = /^#case-(\d+)(-team)?$/.exec(hash)
      const source = ticketDraftLink(hash)
      if (match) {
        const target = workspace === 'personal' && match[2] ? 'team' : workspace
        const ticketId = Number(match[1])
        // A notification is also a retry of the workspace check. Don't use a
        // previous denial (or an error with stale data) as the new verdict.
        const listFilter = {
          queryKey: ['adty-tickets', userId, target, 'list'],
        }
        const last = queryClient.getQueryCache().find<TicketListResult | null>({
          ...listFilter,
          exact: false,
          type: 'active',
        })?.state
        const recheck =
          last?.status === 'error' ||
          last?.data === null ||
          (target === 'team' && last?.data?.canViewTeam === false)
        // Invalidation alone reuses the initial GET until it first resolves.
        const filter = { queryKey: ticketDetailKey(userId, target, ticketId) }
        void queryClient.cancelQueries(filter)
        if (recheck) {
          void queryClient.resetQueries(listFilter)
          // Drop the previous detail observer even for the same notification.
          // Only a successful list may start the replacement read.
          setAccessCheck((value) => value + 1)
        } else {
          void queryClient.invalidateQueries(filter)
        }
        setCreateOpen(false)
        setScope(target)
        setPage(1)
        selectTicket(ticketId)
      } else if (
        workspace === 'personal' &&
        (source || hash === '#new-ticket')
      ) {
        if (!source) {
          window.history.replaceState(
            window.history.state,
            '',
            window.location.pathname + window.location.search
          )
          setScope('personal')
          setPage(1)
          selectTicket(null)
        }
        openLink(source)
        setCreateOpen(true)
      } else {
        return
      }
      document.querySelector('#tickets')?.scrollIntoView?.()
    }
    readLink()
    window.addEventListener('hashchange', readLink)
    return () => window.removeEventListener('hashchange', readLink)
  }, [openLink, queryClient, selectTicket, userId, workspace])

  const detail = useAuthQuery<TicketDetail | null>({
    queryKey: [
      ...ticketDetailKey(userId, scope, selected),
      props.epoch,
      accessCheck,
    ],
    enabled: selected !== null && list.isSuccess && !scopeDenied,
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchInterval: (q) => {
      if (q.state.status === 'error' || q.state.data === null) return false
      const ticket = q.state.data?.ticket
      const legacyTeam =
        !isAdminView &&
        !list.data?.teamId &&
        (scope === 'team' || ticket?.team_shared)
      if (ticket?.status === 'closed' && !legacyTeam) return false
      return 30_000
    },
    queryFn: (context) => {
      if (selected === null) {
        throw new Error(t('Failed to load data'))
      }
      return readTicketQuery(
        context,
        fetchTicketDetail(selected, scope, t, context.signal)
      )
    },
  })
  // My tickets also contains the customer's own team-shared tickets. A
  // closed detail stops polling, but the list still reports membership.
  const ticket = detail.data?.ticket
  const teamMismatch =
    !isAdminView &&
    Boolean(
      list.data &&
      ticket &&
      (scope === 'team' || ticket.team_shared) &&
      (!list.data.canViewTeam ||
        (list.data.teamId &&
          ticket.team_id > 0 &&
          ticket.team_id !== list.data.teamId))
    )
  const denied = scopeDenied || teamMismatch || detail.data === null
  const listUnavailable = list.isError && !detail.data
  const detailData =
    denied || !list.data ? undefined : (detail.data ?? undefined)
  useEffect(() => {
    if ((!scopeDenied && !teamMismatch) || selected === null) return
    revokeTicketDetail(queryClient, userId, scope, selected)
  }, [scopeDenied, teamMismatch, queryClient, userId, scope, selected])

  const draftKey = JSON.stringify([
    ...ticketDetailKey(userId, scope, selected),
    scope === 'team' || ticket?.team_shared ? ticket?.team_id : undefined,
  ])
  const draft = useTicketSession((state) => state.replies[draftKey])
  const reply = draft?.reply ?? ''
  const note = draft?.note ?? ''

  const updateDraft = (field: 'reply' | 'note', value: string) => {
    useTicketSession.setState(({ replies }) => ({
      replies: {
        ...replies,
        [draftKey]: { ...replies[draftKey], [field]: value },
      },
    }))
  }

  const clearSubmitted = (field: 'reply' | 'note', submitted: string) => {
    const state = useTicketSession.getState()
    if (
      state.epoch === props.epoch &&
      state.replies[draftKey]?.[field] === submitted
    ) {
      updateDraft(field, '')
    }
  }

  const effectiveImageMessage = resolveEffectiveImageMessage(
    detailData?.messages,
    userId,
    imageMessage
  )

  const actions = useTicketActions({
    userId,
    scope,
    selected,
    draftKey,
    reply,
    note,
    listParams: filters.listParams,
    detailData,
    imagePolicy: list.data?.imagePolicy,
    effectiveImageMessage,
    create,
    setPending,
    setPage,
    setScope,
    setCreateOpen,
    selectTicket,
    clearSubmittedDraft: clearSubmitted,
  })

  const tickets = list.data?.tickets ?? []
  const total = list.data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(total / TICKET_PAGE_SIZE))
  const canManage = Boolean(list.data?.can_manage)
  const canViewTeam = Boolean(list.data?.canViewTeam)
  const showPolicyButton = Boolean(
    workspace === 'platform' && isRoot && list.data?.imagePolicy
  )

  return (
    <div
      id='tickets'
      className='border-border bg-card overflow-hidden rounded-2xl border'
    >
      {!isAdminView && list.data && !scopeDenied && (
        <TicketUploadFailures
          selected={selected}
          scope={scope}
          teamId={list.data.teamId}
          detail={detailData}
          imagePolicy={list.data.imagePolicy}
          busy={pending}
          onRetry={actions.retryUpload}
        />
      )}
      {selected !== null ? (
        <TicketDetailView
          key={`${draftKey}-${denied}`}
          scope={scope}
          userId={userId}
          detail={detailData}
          isPending={!denied && !listUnavailable && detail.isPending}
          isError={denied || listUnavailable || detail.isError}
          denied={denied}
          onShowPersonal={
            workspace === 'personal' && scope === 'team'
              ? showPersonalTickets
              : undefined
          }
          isFetching={detail.isFetching || (!list.data && list.isFetching)}
          imagePolicy={list.data?.imagePolicy}
          busy={pending}
          error={actions.error}
          reply={reply}
          note={note}
          assignee={assignee}
          effectiveImageMessage={effectiveImageMessage}
          onBack={() => selectTicket(null)}
          onRefresh={() => void actions.refresh()}
          onReplyChange={(value) => updateDraft('reply', value)}
          onNoteChange={(value) => updateDraft('note', value)}
          onAssigneeChange={setAssignee}
          onImageMessageChange={setImageMessage}
          onSubmitReply={actions.submitReply}
          onSubmitNote={actions.submitNote}
          onUpdateStatus={actions.updateStatus}
          onUploadImages={actions.uploadImages}
          onDeleteImage={actions.deleteImage}
        />
      ) : (
        <div className='flex flex-col'>
          <TicketListToolbar
            isAdminView={isAdminView}
            scope={scope}
            canViewTeam={canViewTeam}
            canManage={canManage}
            allowComplaint={props.allowComplaint === true}
            showPolicyButton={showPolicyButton}
            pending={pending}
            isFetching={list.isFetching}
            searchInput={filters.searchInput}
            statusFilter={filters.statusFilter}
            priorityFilter={filters.priorityFilter}
            typeFilter={filters.typeFilter}
            assigneeInput={filters.assigneeInput}
            dateFrom={filters.dateFrom}
            dateTo={filters.dateTo}
            hasActiveFilters={filters.hasActiveFilters}
            onScopeChange={(value) => {
              if (value === 'personal') return showPersonalTickets()
              setScope(value)
              setPage(1)
            }}
            onOpenCreate={() => {
              create.setComplaint(false)
              setCreateOpen(true)
            }}
            onOpenComplaint={() => {
              create.setComplaint(true)
              setCreateOpen(true)
            }}
            onOpenPolicy={() => setPolicyOpen(true)}
            onExport={() => void actions.exportTickets()}
            onRefresh={() => void actions.refresh()}
            onSearchInputChange={filters.setSearchInput}
            onStatusFilterChange={(value) => {
              filters.setStatusFilter(value)
              setPage(1)
            }}
            onPriorityFilterChange={(value) => {
              filters.setPriorityFilter(value)
              setPage(1)
            }}
            onTypeFilterChange={(value) => {
              filters.setTypeFilter(value)
              setPage(1)
            }}
            onAssigneeInputChange={filters.setAssigneeInput}
            onDateFromChange={(value) => {
              filters.setDateFrom(value)
              setPage(1)
            }}
            onDateToChange={(value) => {
              filters.setDateTo(value)
              setPage(1)
            }}
            onClearFilters={filters.clearFilters}
          />

          <TicketListPanel
            tickets={tickets}
            total={total}
            page={page}
            totalPages={totalPages}
            isAdminView={isAdminView}
            isPending={list.isPending}
            isError={list.isError || scopeDenied}
            isFetching={list.isFetching}
            pending={pending}
            error={actions.error}
            onRetry={() => void list.refetch()}
            onSelectTicket={selectTicket}
            onPrevPage={() => setPage((prev) => Math.max(1, prev - 1))}
            onNextPage={() => setPage((prev) => Math.min(totalPages, prev + 1))}
          />
        </div>
      )}

      {!isAdminView && (
        <TicketCreateDialog
          open={
            createOpen && (!create.complaint || props.allowComplaint === true)
          }
          onOpenChange={setCreateOpen}
          userId={userId}
          canViewTeam={scopeDenied ? false : list.data?.canViewTeam}
          imagePolicy={list.data?.imagePolicy}
          pending={pending}
          error={actions.createError}
          onClearError={() => actions.setCreateError('')}
          onError={actions.setCreateError}
          draft={create}
          onJumpToTicket={(ticket) => {
            setCreateOpen(false)
            setScope(ticket.team_shared ? 'team' : 'personal')
            selectTicket(ticket.id)
          }}
          onSubmit={actions.createTicket}
        />
      )}

      {showPolicyButton && list.data?.imagePolicy && (
        <Dialog
          open={policyOpen}
          onOpenChange={setPolicyOpen}
          title={t('Ticket image limits')}
          contentClassName='sm:max-w-md'
        >
          {policyOpen && (
            <TicketImagePolicySettings
              embedded
              policy={list.data.imagePolicy}
              onSaved={async () => {
                await actions.refresh()
                setPolicyOpen(false)
              }}
            />
          )}
        </Dialog>
      )}
    </div>
  )
}
