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

/** Estimated offset in seconds (`serverEpochSec - clientEpochSec`). */
let serverClockOffsetSeconds = 0
const clockOffsetListeners = new Set<() => void>()

function setServerClockOffsetSeconds(nextOffset: number): void {
  if (nextOffset === serverClockOffsetSeconds) return
  serverClockOffsetSeconds = nextOffset
  for (const listener of clockOffsetListeners) {
    listener()
  }
}

export function subscribeServerClockOffset(listener: () => void): () => void {
  clockOffsetListeners.add(listener)
  return () => {
    clockOffsetListeners.delete(listener)
  }
}

/**
 * Updates the shared server-vs-client clock offset from an HTTP response
 * `Date` header (or explicit Unix seconds from a payload) so local clock skew
 * does not prematurely mark pending payment orders as expired.
 */
export function updateServerClockFromResponseHeaders(
  headers?: Record<string, unknown> | null,
  explicitServerTimeSec?: number
): void {
  const clientSec = Math.floor(Date.now() / 1000)
  if (
    typeof explicitServerTimeSec === 'number' &&
    Number.isFinite(explicitServerTimeSec) &&
    explicitServerTimeSec > 0
  ) {
    setServerClockOffsetSeconds(Math.round(explicitServerTimeSec - clientSec))
    return
  }
  if (!headers) return
  const rawDate = headers.date ?? headers.Date
  if (typeof rawDate !== 'string' || !rawDate.trim()) return
  const parsedMs = Date.parse(rawDate)
  if (!Number.isFinite(parsedMs)) return
  setServerClockOffsetSeconds(Math.round(parsedMs / 1000 - clientSec))
}

export function getServerClockOffsetSeconds(): number {
  return serverClockOffsetSeconds
}

/** Current Unix seconds adjusted by the latest known server clock offset. */
export function getServerNowSeconds(): number {
  return Math.floor(Date.now() / 1000) + serverClockOffsetSeconds
}

/** Resets clock offset in unit tests. */
export function resetServerClockOffsetForTest(): void {
  setServerClockOffsetSeconds(0)
}

/** mm:ss until the server's expiry time; 00:00 once it has passed. */
export function formatCountdown(expireAt: number, nowSeconds: number): string {
  const left = Math.max(0, Math.floor(expireAt - nowSeconds))
  const minutes = Math.floor(left / 60)
  const seconds = left % 60
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
}

/** Current server-adjusted Unix seconds, ticking once a second while enabled and before optional `stopAt`. */
export function useNowSeconds(enabled: boolean, stopAt?: number): number {
  const [now, setNow] = useState(() => getServerNowSeconds())
  const hasStopAt = typeof stopAt === 'number' && stopAt > 0
  const shouldTick = enabled && !(hasStopAt && now >= stopAt)

  useEffect(() => {
    const sync = () => {
      setNow(getServerNowSeconds())
    }
    sync()
    return subscribeServerClockOffset(sync)
  }, [enabled, stopAt])

  useEffect(() => {
    if (!shouldTick) return undefined
    const current = getServerNowSeconds()
    if (hasStopAt && current >= stopAt) {
      setNow(current)
      return undefined
    }
    const timer = window.setInterval(() => {
      const next = getServerNowSeconds()
      setNow(next)
      if (hasStopAt && next >= stopAt) {
        window.clearInterval(timer)
      }
    }, 1000)
    return () => window.clearInterval(timer)
  }, [shouldTick, hasStopAt, stopAt])

  return now
}
