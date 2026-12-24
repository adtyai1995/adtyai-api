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
import { useEffect } from 'react'

import { useAuthQuery } from '@/hooks/use-auth-query'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getModelProbeStatus,
  MODEL_PROBE_STATUS_QUERY_KEY,
  type ModelProbeGroupResult,
} from '../api'
import {
  officialReading,
  useMonitorDeadlines,
  type Expiry,
} from './use-monitor-deadlines'

function currentReading(
  group: ModelProbeGroupResult,
  expired: Expiry
): ModelProbeGroupResult & { metricsExpired?: boolean } {
  // A hybrid group's primary deadline can describe recent site traffic.
  // Its expiry has no bearing on the provider reading.
  const official =
    group.statusReason === 'official' || group.monitorMode === 'official'
  const officialStatus = officialReading(
    group.officialStatus,
    group.officialValidUntil ?? (official ? group.validUntil : undefined),
    group.officialImpacts,
    expired
  )
  const metricsExpired =
    group.monitorMode === 'active'
      ? expired(group.activeMetricsValidUntil) || expired(group.validUntil)
      : expired(group.trafficValidUntil)
  let { trafficStatus, health } = group
  if (group.monitorMode === 'traffic' && expired(group.validUntil)) {
    trafficStatus = 'stale'
  }
  if (group.monitorMode === 'active' && expired(group.validUntil)) {
    health = 'stale'
  }
  const current = { ...group, officialStatus, trafficStatus, health }
  if (metricsExpired && (group.uptime != null || group.avgPingMs != null)) {
    return { ...current, metricsExpired, uptime: null, avgPingMs: null }
  }
  return current
}

export function useModelProbeStatus(options?: {
  enabled?: boolean
  refetchInterval?: number | false
  refreshOnExpiry?: boolean
}) {
  const userId = useAuthStore((s) => s.auth.user?.id ?? 0)
  const query = useAuthQuery({
    queryKey: MODEL_PROBE_STATUS_QUERY_KEY,
    queryFn: async ({ signal }) => {
      const res = requireServerSuccess(await getModelProbeStatus(signal))
      return res.data ?? []
    },
    staleTime: 30 * 1000,
    retry: false,
    enabled: Boolean(userId) && (options?.enabled ?? true),
    refetchInterval: options?.refetchInterval,
    meta: { errorToast: false },
  })

  // A refetch error leaves the previous success in the query cache. It is no
  // longer evidence of current health, including while the user retries.
  const data = query.isError ? undefined : query.data
  const groups = useMonitorDeadlines(data, query.dataUpdatedAt, currentReading)

  // One GET for the whole snapshot. Join any pending manual or periodic read.
  const { refetch, isEnabled } = query
  const needsRefresh =
    isEnabled &&
    (options?.refreshOnExpiry ?? true) &&
    groups.some((group) => group.metricsExpired)
  useEffect(() => {
    if (!needsRefresh) return
    const refresh = () => {
      if (document.visibilityState === 'hidden') return
      document.removeEventListener('visibilitychange', refresh)
      void refetch({ cancelRefetch: false })
    }
    if (document.visibilityState === 'hidden') {
      document.addEventListener('visibilitychange', refresh)
      return () => document.removeEventListener('visibilitychange', refresh)
    }
    refresh()
  }, [needsRefresh, refetch])

  return {
    groups,
    isLoading: query.isLoading,
    isFetching: query.isFetching,
    isError: query.isError,
    error: query.error,
    refetch,
  }
}
