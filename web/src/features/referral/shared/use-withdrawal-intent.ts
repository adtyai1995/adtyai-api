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
import i18next from 'i18next'
import {
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
} from 'react'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

type Draft = { amount: string; method: string; quote?: string }
export type SavedWithdrawalIntent = Draft & {
  key: string
  accepted?: boolean
  receipt?: number
}

export function parseSavedIntent(
  raw: string | null
): SavedWithdrawalIntent | null {
  if (!raw) return null
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    const record = parsed as Record<string, unknown>
    if (
      typeof record.key !== 'string' ||
      record.key.trim() === '' ||
      typeof record.amount !== 'string' ||
      typeof record.method !== 'string'
    ) {
      return null
    }
    if (record.quote !== undefined && typeof record.quote !== 'string') {
      return null
    }
    if (record.accepted !== undefined && typeof record.accepted !== 'boolean') {
      return null
    }
    if (
      record.receipt !== undefined &&
      (typeof record.receipt !== 'number' || !Number.isFinite(record.receipt))
    ) {
      return null
    }
    return {
      amount: record.amount,
      method: record.method,
      ...(record.quote !== undefined ? { quote: record.quote } : {}),
      key: record.key,
      ...(record.accepted !== undefined ? { accepted: record.accepted } : {}),
      ...(record.receipt !== undefined ? { receipt: record.receipt } : {}),
    }
  } catch {
    return null
  }
}

function subscribe(listener: () => void) {
  window.addEventListener('storage', listener)
  window.addEventListener('withdrawal-intent', listener)
  return () => {
    window.removeEventListener('storage', listener)
    window.removeEventListener('withdrawal-intent', listener)
  }
}

// An asynchronous quote belongs to one mounted revision of the form, even when
// the user later reopens it or switches back to identical values.
export function useWithdrawalDraft(fields: readonly unknown[]) {
  const signature = JSON.stringify(fields)
  const revision = useMemo(() => ({ signature }), [signature])
  const current = useRef<typeof revision | null>(null)
  useLayoutEffect(() => {
    current.current = revision
    return () => {
      current.current = null
    }
  }, [revision])
  return useCallback(() => current.current === revision, [revision])
}

export function useWithdrawalIntent(
  path: string,
  siteId: number,
  archived = false
) {
  const userId = useAuthStore((s) => s.auth.user?.id)
  const slot = `adty-withdrawal:${userId}:${siteId}:${path}`
  const readRaw = (): string | null => {
    try {
      const stored = localStorage.getItem(slot)
      if (stored === null) return null
      if (!parseSavedIntent(stored)) {
        try {
          localStorage.removeItem(slot)
        } catch {
          // Ignore storage cleanup failures.
        }
        return null
      }
      return stored
    } catch {
      return null
    }
  }
  const raw = useSyncExternalStore(subscribe, readRaw, () => null)
  const saved = useMemo(() => parseSavedIntent(raw), [raw])
  const storageError = () =>
    new Error(
      i18next.t(
        'This withdrawal attempt was not sent. Enable browser storage or free up space, then retry.'
      )
    )
  const current = (): SavedWithdrawalIntent | null =>
    parseSavedIntent(readRaw())
  const write = (value: SavedWithdrawalIntent | null) => {
    try {
      if (value) localStorage.setItem(slot, JSON.stringify(value))
      else localStorage.removeItem(slot)
    } catch {
      return false
    }
    try {
      window.dispatchEvent(new Event('withdrawal-intent'))
    } catch {
      // Ignore dispatch failures outside browser environments.
    }
    return true
  }
  function requireScope() {
    if (
      !userId ||
      userId !== useAuthStore.getState().auth.user?.id ||
      (siteId <= 0 &&
        !(siteId === 0 && path === '/api/user/referral/withdrawals'))
    ) {
      throw new Error(i18next.t('Invalid parameters'))
    }
  }
  async function lookup(previous: SavedWithdrawalIntent) {
    requireScope()
    const res = await api.get<{ success: boolean; data: { id: number } }>(
      `${path}/by-key`,
      {
        params: {
          site_id: siteId,
          ...(archived ? { archived_site_id: siteId } : {}),
        },
        headers: { 'Idempotency-Key': previous.key },
      }
    )
    const id = requireServerSuccess(res.data).data?.id
    if (!Number.isSafeInteger(id) || id < 0) {
      throw new Error(i18next.t('Invalid response'))
    }
    requireScope()
    if (current()?.key !== previous.key) {
      throw new Error(i18next.t('Check previous request'))
    }
    if (id) write({ ...previous, accepted: true, receipt: id })
    return id
  }

  async function prepare(draft: Draft) {
    requireScope()
    // Reserve before sending. Two tabs opening the same form share the reservation.
    const reserve = () => {
      let previous
      try {
        previous = parseSavedIntent(localStorage.getItem(slot))
      } catch {
        // An unreadable slot may already hold the key of a submitted withdrawal.
        throw new Error(
          i18next.t(
            'Cannot check previous withdrawals. Allow storage in this browser and retry without clearing site data.'
          )
        )
      }
      if (previous) return { previous, key: previous.key }
      const key = crypto.randomUUID().replaceAll('-', '').slice(0, 28)
      if (!write({ ...draft, key })) throw storageError()
      const reserved = parseSavedIntent(readRaw())
      if (!reserved) throw storageError()
      if (reserved.key !== key) {
        throw new Error(i18next.t('Check previous request'))
      }
      return { previous: null, key }
    }
    const { previous, key } = navigator.locks
      ? await navigator.locks.request(slot, reserve)
      : reserve()
    if (previous) {
      if (previous.accepted || (await lookup(previous))) return null
      // A negative read can race an in-flight POST. Even an edited draft must
      // reuse this key, so at most one version can ever reach the ledger.
      write({ ...draft, key })
    }
    requireScope()
    return key
  }
  function clear(key: string) {
    if (current()?.key === key) write(null)
  }
  return {
    saved,
    prepare,
    clear,
    accept: (key: string, receipt?: number) => {
      const pending = current()
      if (pending?.key === key) write({ ...pending, accepted: true, receipt })
    },
    check: () => {
      const latest = current()
      return latest ? lookup(latest) : Promise.resolve(0)
    },
  }
}
