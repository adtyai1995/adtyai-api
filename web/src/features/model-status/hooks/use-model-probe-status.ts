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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getModelProbeStatus, MODEL_PROBE_STATUS_QUERY_KEY } from '../api'
import type { ChannelReading } from '../lib/channel-monitoring'
import {
  officialReading,
  useMonitorDeadlines,
  type Expiry,
} from './use-monitor-deadlines'

function currentReading(
  group: ChannelReading,
  expired: Expiry
): ChannelReading {
  const currentExpired = expired(group.validUntil)
  const trafficExpired = expired(group.trafficValidUntil)
  const activeExpired = expired(group.activeMetricsValidUntil)
  const official =
    group.statusReason === 'official' || group.monitorMode === 'official'
  const officialStatus = officialReading(
    group.officialStatus ?? (official ? group.health : undefined),
    group.officialValidUntil ?? (official ? group.validUntil : undefined),
    group.officialImpacts,
    expired
  )
  const siteReading =
    group.statusReason === 'traffic' || group.monitorMode === 'traffic'
  const lostSupport =
    trafficExpired &&
    siteReading &&
    (group.health ?? group.trafficStatus) === 'operational'
  let health = group.health
  if (currentExpired || lostSupport) health = 'stale'
  // A lower-severity incident may still be live after the selected one ends.
  if (
    official &&
    officialStatus &&
    (group.officialImpacts || !currentExpired)
  ) {
    health = officialStatus
  }
  if (
    !currentExpired &&
    !trafficExpired &&
    !activeExpired &&
    officialStatus === group.officialStatus &&
    health === group.health
  ) {
    return group
  }
  return {
    ...group,
    health,
    officialStatus,
    trafficExpired,
    activeExpired,
    trafficStatus:
      trafficExpired && group.trafficStatus === 'operational'
        ? 'stale'
        : group.trafficStatus,
  }
}

export function useModelProbeStatus(options?: {
  enabled?: boolean
  refetchInterval?: number | false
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

  return {
    groups,
    isLoading: query.isLoading,
    isFetching: query.isFetching,
    isError: query.isError,
    error: query.error,
    refetch: query.refetch,
  }
}
