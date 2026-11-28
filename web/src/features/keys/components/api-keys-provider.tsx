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
import React, { useState, useCallback, useRef, useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import useDialogState from '@/hooks/use-dialog'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { fetchTokenKey, fetchTokenKeysBatch } from '../api'
import { ERROR_MESSAGES } from '../constants'
import type { ApiKey, ApiKeysDialogType } from '../types'

const RESOLVED_KEY_TTL_MS = 2 * 60 * 1000

type ApiKeysContextType = {
  open: ApiKeysDialogType | null
  setOpen: (str: ApiKeysDialogType | null) => void
  currentRow: ApiKey | null
  setCurrentRow: React.Dispatch<React.SetStateAction<ApiKey | null>>
  initialCreateGroup: string | null
  setInitialCreateGroup: React.Dispatch<React.SetStateAction<string | null>>
  refreshTrigger: number
  triggerRefresh: () => void
  resolvedKey: string
  setResolvedKey: React.Dispatch<React.SetStateAction<string>>
  resolveRealKey: (id: number) => Promise<string | null>
  resolveRealKeysBatch: (ids: number[]) => Promise<Record<number, string>>
  evictResolvedKeys: (ids?: number[]) => void
  resolvedKeys: Record<number, string>
  loadingKeys: Record<number, boolean>
  copiedKeyId: number | null
  markKeyCopied: (id: number) => void
}

const ApiKeysContext = React.createContext<ApiKeysContextType | null>(null)

function isAbortError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const candidate = error as { name?: unknown; code?: unknown }
  return (
    candidate.name === 'AbortError' ||
    candidate.name === 'CanceledError' ||
    candidate.code === 'ERR_CANCELED'
  )
}

export function ApiKeysProvider({ children }: { children: React.ReactNode }) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const { requestVerification, cancel, dialogProps } = useSecureVerification()
  const [open, setOpen] = useDialogState<ApiKeysDialogType>(null)
  const [currentRow, setCurrentRow] = useState<ApiKey | null>(null)
  const [initialCreateGroup, setInitialCreateGroup] = useState<string | null>(
    null
  )
  const [refreshTrigger, setRefreshTrigger] = useState(0)
  const [resolvedKey, setResolvedKey] = useState('')

  const [resolvedKeys, setResolvedKeys] = useState<Record<number, string>>({})
  const [loadingKeys, setLoadingKeys] = useState<Record<number, boolean>>({})
  const resolvedKeysRef = useRef<Record<number, string>>({})
  const resolvedKeyExpiresRef = useRef<Record<number, number>>({})
  const keyTimersRef = useRef<Record<number, ReturnType<typeof setTimeout>>>({})
  const pendingRequests = useRef<Record<number, Promise<string | null>>>({})
  const abortControllersRef = useRef<Set<AbortController>>(new Set())
  const epochRef = useRef(0)

  const [copiedKeyId, setCopiedKeyId] = useState<number | null>(null)
  const copiedTimerRef = useRef<ReturnType<typeof setTimeout>>(undefined)

  const clearKeyTimer = useCallback((id: number) => {
    const timer = keyTimersRef.current[id]
    if (timer !== undefined) {
      clearTimeout(timer)
      delete keyTimersRef.current[id]
    }
  }, [])

  const evictResolvedKeys = useCallback(
    (ids?: number[]) => {
      if (!ids) {
        epochRef.current += 1
        for (const controller of abortControllersRef.current) {
          controller.abort()
        }
        abortControllersRef.current.clear()
        for (const idKey of Object.keys(keyTimersRef.current)) {
          clearKeyTimer(Number(idKey))
        }
        resolvedKeysRef.current = {}
        resolvedKeyExpiresRef.current = {}
        pendingRequests.current = {}
        setResolvedKeys({})
        setLoadingKeys({})
        setResolvedKey('')
        return
      }

      if (ids.length === 0) return
      const nextResolved = { ...resolvedKeysRef.current }
      let changed = false
      for (const id of ids) {
        clearKeyTimer(id)
        delete resolvedKeyExpiresRef.current[id]
        delete pendingRequests.current[id]
        if (id in nextResolved) {
          delete nextResolved[id]
          changed = true
        }
      }
      if (changed) {
        resolvedKeysRef.current = nextResolved
        setResolvedKeys(nextResolved)
      }
    },
    [clearKeyTimer]
  )

  const storeResolvedKeys = useCallback(
    (entries: Record<number, string>) => {
      const now = Date.now()
      const nextResolved = { ...resolvedKeysRef.current }
      for (const [idStr, value] of Object.entries(entries)) {
        const id = Number(idStr)
        nextResolved[id] = value
        resolvedKeyExpiresRef.current[id] = now + RESOLVED_KEY_TTL_MS
        clearKeyTimer(id)
        keyTimersRef.current[id] = setTimeout(() => {
          delete keyTimersRef.current[id]
          delete resolvedKeyExpiresRef.current[id]
          if (id in resolvedKeysRef.current) {
            const updated = { ...resolvedKeysRef.current }
            delete updated[id]
            resolvedKeysRef.current = updated
            setResolvedKeys(updated)
          }
        }, RESOLVED_KEY_TTL_MS)
      }
      resolvedKeysRef.current = nextResolved
      setResolvedKeys(nextResolved)
    },
    [clearKeyTimer]
  )

  const getValidCachedKey = useCallback(
    (id: number): string | undefined => {
      const value = resolvedKeysRef.current[id]
      if (!value) return undefined
      const expiresAt = resolvedKeyExpiresRef.current[id] ?? 0
      if (expiresAt <= Date.now()) {
        evictResolvedKeys([id])
        return undefined
      }
      return value
    },
    [evictResolvedKeys]
  )

  useEffect(() => {
    evictResolvedKeys()
    cancel()
    return () => {
      evictResolvedKeys()
      clearTimeout(copiedTimerRef.current)
    }
  }, [userId, sessionId, evictResolvedKeys, cancel])

  const markKeyCopied = useCallback((id: number) => {
    setCopiedKeyId(id)
    clearTimeout(copiedTimerRef.current)
    copiedTimerRef.current = setTimeout(() => setCopiedKeyId(null), 2000)
  }, [])

  const triggerRefresh = useCallback(() => {
    evictResolvedKeys()
    setRefreshTrigger((prev) => prev + 1)
  }, [evictResolvedKeys])

  const obtainApiKeyReadProof = useCallback(
    async (
      context: { token_id: number } | { token_ids: number[] }
    ): Promise<string | null> => {
      const proof = await requestVerification({
        scope: 'api_key.read',
        context,
        title: t('Verify your identity'),
        description: t(
          'Viewing or copying a full API key requires security verification.'
        ),
      })
      return proof?.proof_token ?? null
    },
    [requestVerification, t]
  )

  const resolveRealKey = useCallback(
    async (id: number): Promise<string | null> => {
      const cached = getValidCachedKey(id)
      if (cached) return cached
      if (id in pendingRequests.current) return pendingRequests.current[id]

      const requestEpoch = epochRef.current
      const controller = new AbortController()
      abortControllersRef.current.add(controller)

      let request: Promise<string | null> | null = null
      request = (async () => {
        try {
          const proofToken = await obtainApiKeyReadProof({ token_id: id })
          if (
            !proofToken ||
            controller.signal.aborted ||
            epochRef.current !== requestEpoch
          ) {
            return null
          }

          setLoadingKeys((prev) => ({ ...prev, [id]: true }))
          const res = await fetchTokenKey(id, {
            headers: { 'X-Security-Proof': proofToken },
            signal: controller.signal,
          })
          if (controller.signal.aborted || epochRef.current !== requestEpoch) {
            return null
          }
          if (res.success && res.data?.key) {
            const fullKey = `sk-${res.data.key}`
            storeResolvedKeys({ [id]: fullKey })
            return fullKey
          }
          handleServerError(res, t(ERROR_MESSAGES.UNEXPECTED))
          return null
        } catch (error) {
          if (
            controller.signal.aborted ||
            epochRef.current !== requestEpoch ||
            isAbortError(error)
          ) {
            return null
          }
          handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
          return null
        } finally {
          abortControllersRef.current.delete(controller)
          if (pendingRequests.current[id] === request) {
            delete pendingRequests.current[id]
          }
          setLoadingKeys((prev) => {
            if (!(id in prev)) return prev
            const next = { ...prev }
            delete next[id]
            return next
          })
        }
      })()

      pendingRequests.current[id] = request
      return request
    },
    [getValidCachedKey, obtainApiKeyReadProof, storeResolvedKeys, t]
  )

  const resolveRealKeysBatch = useCallback(
    async (ids: number[]): Promise<Record<number, string>> => {
      const cachedMap: Record<number, string> = {}
      const uncachedIds: number[] = []
      for (const id of ids) {
        const cached = getValidCachedKey(id)
        if (cached) {
          cachedMap[id] = cached
        } else {
          uncachedIds.push(id)
        }
      }
      if (uncachedIds.length === 0) {
        return cachedMap
      }

      const requestEpoch = epochRef.current
      const controller = new AbortController()
      abortControllersRef.current.add(controller)

      try {
        const proofToken = await obtainApiKeyReadProof({
          token_ids: uncachedIds,
        })
        if (
          !proofToken ||
          controller.signal.aborted ||
          epochRef.current !== requestEpoch
        ) {
          return {}
        }

        setLoadingKeys((prev) => {
          const next = { ...prev }
          for (const id of uncachedIds) next[id] = true
          return next
        })

        const res = await fetchTokenKeysBatch(uncachedIds, {
          headers: { 'X-Security-Proof': proofToken },
          signal: controller.signal,
        })
        if (controller.signal.aborted || epochRef.current !== requestEpoch) {
          return {}
        }
        if (res.success && res.data?.keys) {
          const newKeys: Record<number, string> = {}
          for (const [idStr, key] of Object.entries(res.data.keys)) {
            newKeys[Number(idStr)] = `sk-${key}`
          }
          storeResolvedKeys(newKeys)
          return { ...cachedMap, ...newKeys }
        }
        handleServerError(res, t(ERROR_MESSAGES.UNEXPECTED))
        return {}
      } catch (error) {
        if (
          controller.signal.aborted ||
          epochRef.current !== requestEpoch ||
          isAbortError(error)
        ) {
          return {}
        }
        handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
        return {}
      } finally {
        abortControllersRef.current.delete(controller)
        setLoadingKeys((prev) => {
          const next = { ...prev }
          for (const id of uncachedIds) delete next[id]
          return next
        })
      }
    },
    [getValidCachedKey, obtainApiKeyReadProof, storeResolvedKeys, t]
  )

  return (
    <>
      <ApiKeysContext
        value={{
          open,
          setOpen,
          currentRow,
          setCurrentRow,
          initialCreateGroup,
          setInitialCreateGroup,
          refreshTrigger,
          triggerRefresh,
          resolvedKey,
          setResolvedKey,
          resolveRealKey,
          resolveRealKeysBatch,
          evictResolvedKeys,
          resolvedKeys,
          loadingKeys,
          copiedKeyId,
          markKeyCopied,
        }}
      >
        {children}
      </ApiKeysContext>
      <SecureVerificationDialog {...dialogProps} />
    </>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export const useApiKeys = () => {
  const apiKeysContext = React.useContext(ApiKeysContext)

  if (!apiKeysContext) {
    throw new Error('useApiKeys has to be used within <ApiKeysContext>')
  }

  return apiKeysContext
}
