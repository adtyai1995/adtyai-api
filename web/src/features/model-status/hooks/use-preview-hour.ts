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

import { currentMonitorHour, MONITOR_HOUR_MS } from '../lib/channel-monitoring'

/** Track the current UTC wall-clock hour, refreshing cleanly at hour boundaries. */
export function usePreviewHour(): number {
  const [hour, setHour] = useState(() => currentMonitorHour())
  useEffect(() => {
    let timer: number
    function refresh() {
      window.clearTimeout(timer)
      const now = Date.now()
      setHour(currentMonitorHour(now))
      timer = window.setTimeout(
        refresh,
        MONITOR_HOUR_MS - (now % MONITOR_HOUR_MS)
      )
    }
    refresh()
    window.addEventListener('pageshow', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('pageshow', refresh)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [])
  return hour
}
