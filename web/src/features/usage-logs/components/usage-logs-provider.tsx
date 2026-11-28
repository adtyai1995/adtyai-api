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
/* eslint-disable react-refresh/only-export-components */
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react'

import { canViewAllLogs } from '@/lib/adty-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { UsageLog } from '../data/schema'
import type { ChannelAffinityInfo, TaskLog } from '../types'

export type LogsViewScope = 'all' | 'self'
export type LogsViewAccess = 'self' | 'admin' | 'root'

/**
 * adty: an admin only gets the site-wide view with the "logs and statistics"
 * permission (canViewAllLogs); root always does.
 */
function resolveLogsViewAccess(
  role: number,
  viewScope: LogsViewScope,
  canViewAll: boolean = role === ROLE.SUPER_ADMIN
): LogsViewAccess {
  if (viewScope !== 'all' || role < ROLE.ADMIN || !canViewAll) return 'self'
  return role === ROLE.SUPER_ADMIN ? 'root' : 'admin'
}

interface UsageLogsContextValue {
  selectedUserId: number | null
  setSelectedUserId: (userId: number | null) => void
  userInfoDialogOpen: boolean
  setUserInfoDialogOpen: (open: boolean) => void
  affinityTarget: ChannelAffinityInfo | null
  setAffinityTarget: (target: ChannelAffinityInfo | null) => void
  affinityDialogOpen: boolean
  setAffinityDialogOpen: (open: boolean) => void
  detailsLog: UsageLog | null
  detailsDialogOpen: boolean
  setDetailsDialogOpen: (open: boolean) => void
  openDetailsLog: (log: UsageLog) => void
  taskDetailsLog: TaskLog | null
  taskDetailsDialogOpen: boolean
  setTaskDetailsDialogOpen: (open: boolean) => void
  openTaskDetails: (log: TaskLog) => void
  taskArtifactsLog: TaskLog | null
  taskArtifactsDialogOpen: boolean
  setTaskArtifactsDialogOpen: (open: boolean) => void
  openTaskArtifacts: (log: TaskLog) => void
  legacyAudioTaskId: string | null
  legacyAudioDialogOpen: boolean
  setLegacyAudioDialogOpen: (open: boolean) => void
  openLegacyAudio: (taskId: string) => void
  sensitiveVisible: boolean
  setSensitiveVisible: (visible: boolean) => void
  viewScope: LogsViewScope
  setViewScope: (scope: LogsViewScope) => void
}

const UsageLogsContext = createContext<UsageLogsContextValue | undefined>(
  undefined
)

export function UsageLogsProvider({ children }: { children: ReactNode }) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [selectedUserId, setSelectedUserId] = useState<number | null>(null)
  const [userInfoDialogOpen, setUserInfoDialogOpen] = useState(false)
  const [affinityTarget, setAffinityTarget] =
    useState<ChannelAffinityInfo | null>(null)
  const [affinityDialogOpen, setAffinityDialogOpen] = useState(false)
  const [detailsLog, setDetailsLog] = useState<UsageLog | null>(null)
  const [detailsDialogOpen, setDetailsDialogOpen] = useState(false)
  const [taskDetailsLog, setTaskDetailsLog] = useState<TaskLog | null>(null)
  const [taskDetailsDialogOpen, setTaskDetailsDialogOpen] = useState(false)
  const [taskArtifactsLog, setTaskArtifactsLog] = useState<TaskLog | null>(null)
  const [taskArtifactsDialogOpen, setTaskArtifactsDialogOpen] = useState(false)
  const [legacyAudioTaskId, setLegacyAudioTaskId] = useState<string | null>(
    null
  )
  const [legacyAudioDialogOpen, setLegacyAudioDialogOpen] = useState(false)
  const [sensitiveVisible, setSensitiveVisible] = useState(true)
  const [viewScope, setViewScope] = useState<LogsViewScope>('all')

  // Reset all dialog targets when the authenticated user changes.
  useEffect(() => {
    setSelectedUserId(null)
    setUserInfoDialogOpen(false)
    setAffinityTarget(null)
    setAffinityDialogOpen(false)
    setDetailsLog(null)
    setDetailsDialogOpen(false)
    setTaskDetailsLog(null)
    setTaskDetailsDialogOpen(false)
    setTaskArtifactsLog(null)
    setTaskArtifactsDialogOpen(false)
    setLegacyAudioTaskId(null)
    setLegacyAudioDialogOpen(false)
  }, [userId])

  const openDetailsLog = useCallback((log: UsageLog) => {
    setDetailsLog(log)
    setDetailsDialogOpen(true)
  }, [])

  const openTaskDetails = useCallback((log: TaskLog) => {
    setTaskDetailsLog(log)
    setTaskDetailsDialogOpen(true)
  }, [])

  const openTaskArtifacts = useCallback((log: TaskLog) => {
    setTaskArtifactsLog(log)
    setTaskArtifactsDialogOpen(true)
  }, [])

  const openLegacyAudio = useCallback((taskId: string) => {
    setLegacyAudioTaskId(taskId)
    setLegacyAudioDialogOpen(true)
  }, [])

  const value = useMemo<UsageLogsContextValue>(
    () => ({
      selectedUserId,
      setSelectedUserId,
      userInfoDialogOpen,
      setUserInfoDialogOpen,
      affinityTarget,
      setAffinityTarget,
      affinityDialogOpen,
      setAffinityDialogOpen,
      detailsLog,
      detailsDialogOpen,
      setDetailsDialogOpen,
      openDetailsLog,
      taskDetailsLog,
      taskDetailsDialogOpen,
      setTaskDetailsDialogOpen,
      openTaskDetails,
      taskArtifactsLog,
      taskArtifactsDialogOpen,
      setTaskArtifactsDialogOpen,
      openTaskArtifacts,
      legacyAudioTaskId,
      legacyAudioDialogOpen,
      setLegacyAudioDialogOpen,
      openLegacyAudio,
      sensitiveVisible,
      setSensitiveVisible,
      viewScope,
      setViewScope,
    }),
    [
      selectedUserId,
      userInfoDialogOpen,
      affinityTarget,
      affinityDialogOpen,
      detailsLog,
      detailsDialogOpen,
      openDetailsLog,
      taskDetailsLog,
      taskDetailsDialogOpen,
      openTaskDetails,
      taskArtifactsLog,
      taskArtifactsDialogOpen,
      openTaskArtifacts,
      legacyAudioTaskId,
      legacyAudioDialogOpen,
      openLegacyAudio,
      sensitiveVisible,
      viewScope,
    ]
  )

  return (
    <UsageLogsContext.Provider value={value}>
      {children}
    </UsageLogsContext.Provider>
  )
}

export function useUsageLogsContext() {
  const context = useContext(UsageLogsContext)
  if (!context) {
    throw new Error('useUsageLogsContext must be used within UsageLogsProvider')
  }
  return context
}

/**
 * Resolves the effective admin scope for usage logs: whether the current
 * user is allowed to view all users' logs (`canManageScope`), and whether
 * their current view preference (`viewScope`) has that scope active
 * (`isAdminView`). Data fetching and admin-only UI should key off
 * `isAdminView` rather than raw role, so an admin who switches to "only
 * mine" is treated exactly like a regular user for that view.
 */
export function useLogsViewScope() {
  const user = useAuthStore((state) => state.auth.user)
  const role = user?.role ?? ROLE.GUEST
  const { viewScope, setViewScope } = useUsageLogsContext()
  const canViewAll = canViewAllLogs(user)
  const canManageScope = role >= ROLE.ADMIN && canViewAll
  const viewAccess = resolveLogsViewAccess(role, viewScope, canViewAll)
  const isAdminView = viewAccess !== 'self'
  const isRootView = viewAccess === 'root'

  return {
    canManageScope,
    viewScope,
    setViewScope,
    isAdminView,
    isRootView,
    viewAccess,
  }
}
