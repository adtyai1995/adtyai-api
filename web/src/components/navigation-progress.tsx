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
import { useRouterState } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'

export function NavigationProgress() {
  const status = useRouterState({ select: (s) => s.status })
  const [progress, setProgress] = useState(0)
  const [visible, setVisible] = useState(false)
  const hideTimerRef = useRef<number | null>(null)
  const trickleTimerRef = useRef<number | null>(null)

  useEffect(() => {
    const clearTimers = () => {
      if (hideTimerRef.current !== null) {
        window.clearTimeout(hideTimerRef.current)
        hideTimerRef.current = null
      }
      if (trickleTimerRef.current !== null) {
        window.clearInterval(trickleTimerRef.current)
        trickleTimerRef.current = null
      }
    }

    if (status === 'pending') {
      clearTimers()
      setVisible(true)
      setProgress(22)
      trickleTimerRef.current = window.setInterval(() => {
        setProgress((prev) => (prev < 88 ? prev + (90 - prev) * 0.18 : prev))
      }, 220)
    } else if (visible) {
      clearTimers()
      setProgress(100)
      hideTimerRef.current = window.setTimeout(() => {
        setVisible(false)
        setProgress(0)
      }, 220)
    }

    return clearTimers
  }, [status, visible])

  if (!visible) return null

  return (
    <div
      aria-hidden='true'
      className='pointer-events-none fixed inset-x-0 top-0 z-[9999] h-0.5 overflow-hidden'
    >
      <div
        className='bg-muted-foreground h-full origin-left shadow-[0_0_8px_var(--muted-foreground)] motion-safe:transition-transform motion-safe:duration-200 motion-safe:ease-out'
        style={{
          transform: `scaleX(${Math.min(100, Math.max(0, progress)) / 100})`,
        }}
      />
    </div>
  )
}
