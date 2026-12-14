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

const HOUR_MS = 3_600_000

// Shanghai's UTC offset is a whole number of hours, so its hour boundaries
// coincide with the Unix clock's. Recheck on resume after a suspended tab.
export function useDashboardHour() {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    let timer: number
    function refresh() {
      const current = Date.now()
      setNow((previous) =>
        Math.floor(current / HOUR_MS) === Math.floor(previous / HOUR_MS)
          ? previous
          : current
      )
      window.clearTimeout(timer)
      timer = window.setTimeout(refresh, HOUR_MS - (current % HOUR_MS))
    }
    refresh()
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [])
  return now
}
