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
import { useCallback, useEffect, useRef, useState } from 'react'

import type { TwoFAStatus } from '@/features/profile/types'
import { AuthOperationError } from '@/lib/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { get2FAStatus } from '../api'

// ============================================================================
// Two-FA Hook
// ============================================================================

const DEFAULT_STATUS: TwoFAStatus = {
  enabled: false,
  locked: false,
  backup_codes_remaining: 0,
}

export function useTwoFA(enabled = true) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const [loading, setLoading] = useState(true)
  const [status, setStatus] = useState<TwoFAStatus>(DEFAULT_STATUS)
  const [error, setError] = useState<string>()
  const controllerRef = useRef<AbortController | null>(null)

  const fetchStatus = useCallback(async () => {
    controllerRef.current?.abort()
    controllerRef.current = null
    if (!enabled || !userId) {
      setStatus(DEFAULT_STATUS)
      setError(undefined)
      setLoading(false)
      return
    }

    const controller = new AbortController()
    controllerRef.current = controller
    try {
      setLoading(true)
      setError(undefined)
      const nextStatus = await get2FAStatus(controller.signal)
      if (controller.signal.aborted || controllerRef.current !== controller) {
        return
      }
      setStatus(nextStatus)
    } catch (err) {
      if (controller.signal.aborted || controllerRef.current !== controller) {
        return
      }
      setError(AuthOperationError.from(err).message)
    } finally {
      if (controllerRef.current === controller) {
        controllerRef.current = null
        setLoading(false)
      }
    }
  }, [enabled, userId])

  useEffect(() => {
    setStatus(DEFAULT_STATUS)
    setError(undefined)
    void fetchStatus()
    return () => {
      controllerRef.current?.abort()
      controllerRef.current = null
    }
  }, [fetchStatus, sessionId])

  return {
    status,
    loading,
    error,
    refetch: fetchStatus,
  }
}
