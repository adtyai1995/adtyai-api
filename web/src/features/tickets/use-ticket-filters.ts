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
import { useEffect, useState } from 'react'

import { TICKET_PAGE_SIZE, type TicketListParams } from './ticket-center-api'
import { parseInitialTicketHashFilters, type TicketScope } from './ticket-types'

export function useTicketFilters(input: {
  workspace: TicketScope
  scope: TicketScope
  page: number
  isAdminView: boolean
  onResetPage: () => void
}) {
  const initialHash = parseInitialTicketHashFilters(
    typeof window !== 'undefined' ? window.location.hash : '',
    input.workspace
  )

  const [searchInput, setSearchInput] = useState('')
  const [appliedSearch, setAppliedSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState(initialHash.status)
  const [priorityFilter, setPriorityFilter] = useState(initialHash.priority)
  const [typeFilter, setTypeFilter] = useState('')
  const [assigneeInput, setAssigneeInput] = useState('')
  const [appliedAssignee, setAppliedAssignee] = useState('')
  const [dateFrom, setDateFrom] = useState('')
  const [dateTo, setDateTo] = useState('')

  const onResetPage = input.onResetPage

  useEffect(() => {
    const timer = window.setTimeout(() => {
      const nextSearch = searchInput.trim()
      const nextAssignee = assigneeInput.trim()
      setAppliedSearch((prev) => {
        if (prev !== nextSearch) onResetPage()
        return nextSearch
      })
      setAppliedAssignee((prev) => {
        if (prev !== nextAssignee) onResetPage()
        return nextAssignee
      })
    }, 300)
    return () => window.clearTimeout(timer)
  }, [searchInput, assigneeInput, onResetPage])

  const listParams: TicketListParams = {
    scope: input.scope,
    q: input.isAdminView && appliedSearch ? appliedSearch : undefined,
    status: input.isAdminView && statusFilter ? statusFilter : undefined,
    priority: input.isAdminView && priorityFilter ? priorityFilter : undefined,
    type: input.isAdminView && typeFilter ? typeFilter : undefined,
    assignee_id:
      input.isAdminView && /^\d+$/.test(appliedAssignee)
        ? appliedAssignee
        : undefined,
    date_from: input.isAdminView && dateFrom ? dateFrom : undefined,
    date_to: input.isAdminView && dateTo ? dateTo : undefined,
    p: input.page,
    page: input.page,
    page_size: TICKET_PAGE_SIZE,
  }

  const hasActiveFilters = Boolean(
    searchInput.trim() ||
    statusFilter ||
    priorityFilter ||
    typeFilter ||
    assigneeInput.trim() ||
    dateFrom ||
    dateTo
  )

  const clearFilters = () => {
    setSearchInput('')
    setAppliedSearch('')
    setStatusFilter('')
    setPriorityFilter('')
    setTypeFilter('')
    setAssigneeInput('')
    setAppliedAssignee('')
    setDateFrom('')
    setDateTo('')
    onResetPage()
  }

  return {
    searchInput,
    setSearchInput,
    statusFilter,
    setStatusFilter,
    priorityFilter,
    setPriorityFilter,
    typeFilter,
    setTypeFilter,
    assigneeInput,
    setAssigneeInput,
    dateFrom,
    setDateFrom,
    dateTo,
    setDateTo,
    listParams,
    hasActiveFilters,
    clearFilters,
  }
}
