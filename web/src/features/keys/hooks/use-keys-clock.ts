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
import { useSyncExternalStore } from 'react'

const CLOCK_INTERVAL_MS = 30_000
let currentTimestamp = Date.now()
let clockTimer: number | null = null
const listeners = new Set<() => void>()

function subscribeKeysClock(listener: () => void): () => void {
  listeners.add(listener)
  if (clockTimer === null && typeof window !== 'undefined') {
    currentTimestamp = Date.now()
    clockTimer = window.setInterval(() => {
      currentTimestamp = Date.now()
      for (const cb of listeners) {
        cb()
      }
    }, CLOCK_INTERVAL_MS)
  }
  return () => {
    listeners.delete(listener)
    if (listeners.size === 0 && clockTimer !== null) {
      window.clearInterval(clockTimer)
      clockTimer = null
    }
  }
}

function getKeysClockSnapshot(): number {
  return currentTimestamp
}

export function useKeysClock(): number {
  return useSyncExternalStore(
    subscribeKeysClock,
    getKeysClockSnapshot,
    getKeysClockSnapshot
  )
}
