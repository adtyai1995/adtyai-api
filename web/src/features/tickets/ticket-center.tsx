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
import { keepPreviousData } from '@tanstack/react-query'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  fetchTicketDetail,
  fetchTicketList,
  resolveEffectiveImageMessage,
  TICKET_PAGE_SIZE,
} from './ticket-center-api'
import {
  TicketCreateDialog,
  type PendingCreateFile,
} from './ticket-create-dialog'
import { TicketDetailView } from './ticket-detail-view'
import { ticketDraftLink } from './ticket-draft'
import { TicketImagePolicySettings } from './ticket-image-policy'
import { TicketListPanel } from './ticket-list-panel'
import { TicketListToolbar } from './ticket-list-toolbar'
import type { TicketScope } from './ticket-types'
import { useTicketActions } from './use-ticket-actions'
import { useTicketFilters } from './use-ticket-filters'

export function TicketCenter(props: { scope?: TicketScope }) {
  const workspace = props.scope ?? 'personal'
  const userId = useAuthStore((state) => state.auth.user?.id)
  return (
    <TicketWorkspace
      key={`${userId}-${workspace}`}
      workspace={workspace}
      userId={userId}
    />
  )
}

function TicketWorkspace(props: { workspace: TicketScope; userId?: number }) {
  const workspace = props.workspace
  const userId = props.userId
  const { t } = useTranslation()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const isAdminView = workspace !== 'personal'

  const [scope, setScope] = useState<TicketScope>(workspace)
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<number | null>(null)
  const [createOpen, setCreateOpen] = useState(false)
  const [policyOpen, setPolicyOpen] = useState(false)

  // Create form state
  const createVersion = useRef(0)
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [type, setType] = useState('other')
  const [priority, setPriority] = useState('normal')
  const [audience, setAudience] = useState('personal')
  const [relatedKind, setRelatedKind] = useState('')
  const [related, setRelated] = useState('')
  const [createFiles, setCreateFiles] = useState<PendingCreateFile[]>([])

  // Detail state
  const [imageMessage, setImageMessage] = useState<number | null>(null)
  const [assignee, setAssignee] = useState('')
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)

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
    setError('')
  }, [])

  // Handle deep-link hashes (#case-123, #case-123-team, #ticket-..., #ticket:kind:ref)
  useEffect(() => {
    function readLink() {
      const hash = window.location.hash
      const match = /^#case-(\d+)(-team)?$/.exec(hash)
      const source = ticketDraftLink(hash)
      if (match) {
        if (workspace === 'personal') setScope(match[2] ? 'team' : 'personal')
        setPage(1)
        selectTicket(Number(match[1]))
      }
      if (source) {
        createVersion.current += 1
        setRelatedKind(source.kind)
        setRelated(source.ref)
        setType(
          source.kind === 'request' || source.kind === 'team_key'
            ? 'api'
            : 'billing'
        )
        setAudience(source.kind.startsWith('team_') ? 'team' : 'personal')
        if (workspace === 'personal') {
          setCreateOpen(true)
        }
      }
      if (match || source) {
        document.querySelector('#tickets')?.scrollIntoView()
      }
    }
    readLink()
    window.addEventListener('hashchange', readLink)
    return () => window.removeEventListener('hashchange', readLink)
  }, [selectTicket, workspace])

  const list = useAuthQuery({
    queryKey: ['adty-tickets', userId, filters.listParams],
    retry: false,
    refetchInterval: (q) => (q.state.status === 'error' ? false : 30_000),
    placeholderData: keepPreviousData,
    queryFn: () => fetchTicketList(filters.listParams, t),
  })

  const detail = useAuthQuery({
    queryKey: ['adty-tickets', userId, scope, 'detail', selected],
    enabled: selected !== null,
    retry: false,
    refetchInterval: (q) => {
      if (q.state.status === 'error') return false
      if (q.state.data?.ticket?.status === 'closed') return false
      return 30_000
    },
    queryFn: () => {
      if (selected === null) {
        throw new Error(t('Failed to load data'))
      }
      return fetchTicketDetail(selected, scope, t)
    },
  })

  const draftKey = JSON.stringify([userId, scope, selected])
  const [drafts, setDrafts] = useState<
    Record<string, { reply?: string; note?: string }>
  >({})
  const reply = drafts[draftKey]?.reply ?? ''
  const note = drafts[draftKey]?.note ?? ''

  const updateDraft = (field: 'reply' | 'note', value: string) => {
    setDrafts((previous) => ({
      ...previous,
      [draftKey]: { ...previous[draftKey], [field]: value },
    }))
  }

  const clearSubmitted = (field: 'reply' | 'note', submitted: string) => {
    setDrafts((previous) =>
      previous[draftKey]?.[field] === submitted
        ? { ...previous, [draftKey]: { ...previous[draftKey], [field]: '' } }
        : previous
    )
  }

  const effectiveImageMessage = resolveEffectiveImageMessage(
    detail.data?.messages,
    userId,
    imageMessage
  )

  const actions = useTicketActions({
    scope,
    selected,
    draftKey,
    reply,
    note,
    listParams: filters.listParams,
    detailData: detail.data,
    imagePolicy: list.data?.imagePolicy,
    effectiveImageMessage,
    createVersion,
    title,
    body,
    type,
    priority,
    relatedKind,
    related,
    createFiles,
    setPending,
    setError,
    setPage,
    setScope,
    setCreateOpen,
    setCreateFiles,
    selectTicket,
    resetCreateFields: () => {
      setTitle('')
      setBody('')
      setRelated('')
      setRelatedKind('')
      setAudience('personal')
      setType('other')
      setPriority('normal')
    },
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
      {selected !== null ? (
        <TicketDetailView
          key={selected}
          scope={scope}
          userId={userId}
          detail={detail.data}
          isPending={detail.isPending}
          isError={detail.isError}
          isFetching={detail.isFetching}
          imagePolicy={list.data?.imagePolicy}
          busy={pending}
          error={error}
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
              setScope(value)
              setPage(1)
            }}
            onOpenCreate={() => {
              setError('')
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
            isError={list.isError}
            isFetching={list.isFetching}
            pending={pending}
            error={error}
            onRetry={() => void list.refetch()}
            onSelectTicket={selectTicket}
            onPrevPage={() => setPage((prev) => Math.max(1, prev - 1))}
            onNextPage={() => setPage((prev) => Math.min(totalPages, prev + 1))}
          />
        </div>
      )}

      {!isAdminView && (
        <TicketCreateDialog
          open={createOpen}
          onOpenChange={setCreateOpen}
          userId={userId}
          canViewTeam={canViewTeam}
          imagePolicy={list.data?.imagePolicy}
          pending={pending}
          error={error}
          onClearError={() => setError('')}
          onError={setError}
          title={title}
          onTitleChange={setTitle}
          body={body}
          onBodyChange={setBody}
          type={type}
          onTypeChange={setType}
          priority={priority}
          onPriorityChange={setPriority}
          audience={audience}
          onAudienceChange={setAudience}
          relatedKind={relatedKind}
          onRelatedKindChange={setRelatedKind}
          related={related}
          onRelatedChange={setRelated}
          createFiles={createFiles}
          onCreateFilesChange={setCreateFiles}
          onDraftMutated={() => {
            createVersion.current += 1
          }}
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
