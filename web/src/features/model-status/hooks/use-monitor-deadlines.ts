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
import { useEffect, useMemo, useState } from 'react'

import type { ModelProbeHealth } from '../api'

const severity = [
  'major_outage',
  'partial_outage',
  'maintenance',
  'degraded',
] as const

export type Expiry = (until?: number) => boolean

// Deadlines are exclusive. An incident ending is not evidence of recovery.
export function officialReading(
  status: ModelProbeHealth | undefined,
  until: number | undefined,
  impacts: Record<string, number> | undefined,
  expired: Expiry
) {
  if (impacts && severity.some((level) => impacts[level] !== undefined)) {
    return (
      severity.find(
        (level) => impacts[level] !== undefined && !expired(impacts[level])
      ) ?? 'stale'
    )
  }
  return expired(until) ? 'stale' : status
}

// Anchor cache hits to the original response time, not the component mount.
export function useMonitorDeadlines<T extends { serverTime?: number }, R>(
  rows: T[] | undefined,
  receivedAt: number,
  read: (row: T, expired: Expiry) => R
) {
  const [through, setThrough] = useState(0)
  const { items, next } = useMemo(() => {
    const now = Math.max(Date.now(), through)
    let next = Infinity
    const items = (rows ?? []).map((row) => {
      const offset = row.serverTime ? receivedAt - row.serverTime * 1000 : 0
      return read(row, (until) => {
        if (until === undefined) return false
        const deadline = until * 1000 + offset
        if (deadline <= now) return true
        next = Math.min(next, deadline)
        return false
      })
    })
    return { items, next }
  }, [rows, receivedAt, through, read])
  useEffect(() => {
    if (!Number.isFinite(next)) return
    const catchUp = () => {
      if (Date.now() >= next) setThrough(Date.now())
    }
    const timer = window.setTimeout(
      () => setThrough(next),
      Math.max(0, next - Date.now())
    )
    document.addEventListener('visibilitychange', catchUp)
    window.addEventListener('pageshow', catchUp)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', catchUp)
      window.removeEventListener('pageshow', catchUp)
    }
  }, [next])
  return items
}
